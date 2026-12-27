package rateshield

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"time"

	"github.com/bshome19/rateshield/internal/refill"
	"github.com/bshome19/rateshield/store"
)

func isValidRate(r float64) bool {
	return r > 0 && !math.IsNaN(r) && !math.IsInf(r, 0)
}

func defaultWindowTTL(window time.Duration) time.Duration {
	if window > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return window * 2
}

// keyPrefix validates a limiter name and returns the prefix it adds to store keys.
// Names cannot contain ":", so two differently named limiters never produce the same store key.
func keyPrefix(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	for _, c := range []byte(name) {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '.' {
			return "", fmt.Errorf("%w: name %q may only contain letters, digits, '-', '_' and '.'", ErrInvalidConfig, name)
		}
	}
	return name + ":", nil
}

// maxKeyBytes is the length up to which keys are stored as they are.
const maxKeyBytes = 256

// storeKey returns the key a limiter uses in its store. Long keys are replaced by their SHA-256 hash,
// because clients can often choose them (a path or header may be a megabyte) and could fill the store.
func storeKey(prefix, key string) string {
	if len(key) > maxKeyBytes {
		sum := sha256.Sum256([]byte(key))
		return prefix + "sha256:" + hex.EncodeToString(sum[:])
	}
	return prefix + key
}

// Policy defines dynamic per-key or per-tenant rate limit parameters.
type Policy struct {
	// Rate is the number of tokens added per second (TokenBucketAlgorithm).
	Rate float64

	// Capacity is the maximum burst size (TokenBucketAlgorithm).
	Capacity int64

	// Limit is the maximum requests per window (window-based algorithms).
	Limit int64

	// Window is the window duration (window-based algorithms).
	Window time.Duration

	// TTL optionally overrides state retention duration (0 uses the limiter's default TTL).
	// Token buckets raise it to at least Capacity / Rate.
	TTL time.Duration
}

// PolicyResolver dynamically resolves rate-limit parameters for a given key. It runs on every request
// with that request's context, so slow lookups should be cached.
// Returning ok=false falls back to the limiter's statically configured parameters.
// An unusable policy (e.g., a zero Limit) also falls back to them, and is reported to Hooks.OnError
// as ErrInvalidConfig. To block a key entirely, reject the request before calling the limiter.
// Note: changing Window mid-flight for the same key shifts bucket numbering (windowNum)
// for Fixed Window and Sliding Window Counter algorithms.
type PolicyResolver func(ctx context.Context, key string) (policy Policy, ok bool)

func (h *Hooks) invalidPolicy(ctx context.Context, key string, p Policy) {
	if h.OnError != nil {
		h.OnError(ctx, key, fmt.Errorf("%w: policy resolver returned an unusable policy %+v; using the limiter's own limits", ErrInvalidConfig, p))
	}
}

// resolveWindowPolicy returns the parameters to enforce for key: those from the resolver if it
// provides a usable policy, otherwise the limiter's own.
func resolveWindowPolicy(ctx context.Context, resolver PolicyResolver, h *Hooks, key string, limit int64, window, ttl time.Duration) (int64, time.Duration, time.Duration) {
	if resolver == nil {
		return limit, window, ttl
	}
	p, ok := resolver(ctx, key)
	if !ok {
		return limit, window, ttl
	}
	if p.Limit <= 0 || p.Window <= 0 || p.TTL < 0 {
		h.invalidPolicy(ctx, key, p)
		return limit, window, ttl
	}
	if p.TTL > 0 {
		ttl = p.TTL
	} else if ttl < p.Window {
		ttl = defaultWindowTTL(p.Window)
	}
	return p.Limit, p.Window, ttl
}

// ==========================================
// Token Bucket Limiter
// ==========================================

// TokenBucketConfig holds the configuration for a TokenBucket limiter.
type TokenBucketConfig struct {
	// Rate is the number of tokens added per second.
	Rate float64

	// Capacity is the maximum number of tokens (burst size).
	Capacity int64

	// Store is the storage backend. The caller closes it; the limiter's Close does not.
	Store store.Store

	// TTL is how long to keep state in storage (default: 1 hour). It is raised automatically
	// when shorter than the time a drained bucket needs to refill (Capacity / Rate).
	TTL time.Duration

	// Hooks optionally receives lifecycle callbacks (allow, deny, error).
	Hooks Hooks

	// PolicyResolver optionally overrides Rate, Capacity, and TTL per key.
	PolicyResolver PolicyResolver

	// Name optionally namespaces this limiter's keys in Store. Limiters that share a store
	// and may see the same keys need distinct names, or they consume each other's quota.
	Name string
}

// TokenBucket implements the token bucket rate limiting algorithm.
type TokenBucket struct {
	keyPrefix      string
	rate           float64
	capacity       int64
	store          store.Store
	ttl            time.Duration
	hooks          Hooks
	policyResolver PolicyResolver
	ownsStore      bool
}

// validateAllowArgs enforces non-empty keys and positive request costs across all limiters.
func validateAllowArgs(key string, n int64) error {
	if key == "" {
		return ErrInvalidKey
	}
	if n <= 0 {
		return ErrInvalidCost
	}
	return nil
}

// NewTokenBucket creates a new TokenBucket rate limiter.
func NewTokenBucket(cfg TokenBucketConfig) (*TokenBucket, error) {
	if !isValidRate(cfg.Rate) || cfg.Capacity <= 0 || cfg.TTL < 0 || cfg.Store == nil {
		return nil, ErrInvalidConfig
	}
	prefix, err := keyPrefix(cfg.Name)
	if err != nil {
		return nil, err
	}

	ttl := cfg.TTL
	if ttl == 0 {
		ttl = time.Hour
	}

	return &TokenBucket{
		keyPrefix:      prefix,
		rate:           cfg.Rate,
		capacity:       cfg.Capacity,
		store:          cfg.Store,
		ttl:            ttl,
		hooks:          cfg.Hooks,
		policyResolver: cfg.PolicyResolver,
	}, nil
}

// Allow checks if a single request is allowed.
func (tb *TokenBucket) Allow(ctx context.Context, key string) (Result, error) {
	return tb.AllowN(ctx, key, 1)
}

// AllowN checks if n requests are allowed atomically.
func (tb *TokenBucket) AllowN(ctx context.Context, key string, n int64) (Result, error) {
	if err := validateAllowArgs(key, n); err != nil {
		return Result{}, err
	}

	rate := tb.rate
	capacity := tb.capacity
	ttl := tb.ttl
	if tb.policyResolver != nil {
		if p, ok := tb.policyResolver(ctx, key); ok {
			if !isValidRate(p.Rate) || p.Capacity <= 0 || p.TTL < 0 {
				tb.hooks.invalidPolicy(ctx, key, p)
			} else {
				rate = p.Rate
				capacity = p.Capacity
				if p.TTL > 0 {
					ttl = p.TTL
				}
			}
		}
	}

	ttl = refill.TTL(ttl, rate, capacity)

	eval, err := tb.store.AllowTokenBucket(ctx, store.TokenBucketRequest{
		Key: storeKey(tb.keyPrefix, key), Rate: rate, Capacity: capacity, Cost: n, TTL: ttl,
	})
	return tb.hooks.finish(ctx, key, capacity, eval, err)
}

// Reset resets the rate limit for a key.
func (tb *TokenBucket) Reset(ctx context.Context, key string) error {
	if key == "" {
		return ErrInvalidKey
	}
	return tb.store.Reset(ctx, storeKey(tb.keyPrefix, key))
}

// Close closes the store if New created it. A store supplied by the caller stays open.
func (tb *TokenBucket) Close() error {
	if !tb.ownsStore {
		return nil
	}
	return tb.store.Close()
}

func (tb *TokenBucket) ownStore() { tb.ownsStore = true }

// ==========================================
// Fixed Window Limiter
// ==========================================

// FixedWindowConfig holds the configuration for a FixedWindow limiter.
type FixedWindowConfig struct {
	// Limit is the maximum number of requests allowed per window.
	Limit int64

	// Window is the duration of the fixed window.
	Window time.Duration

	// Store is the storage backend. The caller closes it; the limiter's Close does not.
	Store store.Store

	// TTL is how long to keep state in storage (default: 2x window).
	TTL time.Duration

	// Hooks optionally receives lifecycle callbacks (allow, deny, error).
	Hooks Hooks

	// PolicyResolver optionally overrides Limit, Window, and TTL per key.
	PolicyResolver PolicyResolver

	// Name optionally namespaces this limiter's keys in Store. Limiters that share a store
	// and may see the same keys need distinct names, or they consume each other's quota.
	Name string
}

// FixedWindow implements the fixed window counter rate limiting algorithm.
type FixedWindow struct {
	keyPrefix      string
	limit          int64
	window         time.Duration
	store          store.Store
	ttl            time.Duration
	hooks          Hooks
	policyResolver PolicyResolver
	ownsStore      bool
}

// NewFixedWindow creates a new FixedWindow rate limiter.
func NewFixedWindow(cfg FixedWindowConfig) (*FixedWindow, error) {
	if cfg.Limit <= 0 || cfg.Window <= 0 || cfg.TTL < 0 || cfg.Store == nil {
		return nil, ErrInvalidConfig
	}
	prefix, err := keyPrefix(cfg.Name)
	if err != nil {
		return nil, err
	}

	ttl := cfg.TTL
	if ttl == 0 {
		ttl = defaultWindowTTL(cfg.Window)
	}

	return &FixedWindow{
		keyPrefix:      prefix,
		limit:          cfg.Limit,
		window:         cfg.Window,
		store:          cfg.Store,
		ttl:            ttl,
		hooks:          cfg.Hooks,
		policyResolver: cfg.PolicyResolver,
	}, nil
}

// Allow checks if a single request is allowed.
func (fw *FixedWindow) Allow(ctx context.Context, key string) (Result, error) {
	return fw.AllowN(ctx, key, 1)
}

// AllowN checks if n requests are allowed atomically.
func (fw *FixedWindow) AllowN(ctx context.Context, key string, n int64) (Result, error) {
	if err := validateAllowArgs(key, n); err != nil {
		return Result{}, err
	}

	limit, window, ttl := resolveWindowPolicy(ctx, fw.policyResolver, &fw.hooks, key, fw.limit, fw.window, fw.ttl)

	eval, err := fw.store.AllowFixedWindow(ctx, store.WindowRequest{
		Key: storeKey(fw.keyPrefix, key), Limit: limit, Window: window, Cost: n, TTL: ttl,
	})
	return fw.hooks.finish(ctx, key, limit, eval, err)
}

// Reset resets the rate limit for a key.
func (fw *FixedWindow) Reset(ctx context.Context, key string) error {
	if key == "" {
		return ErrInvalidKey
	}
	return fw.store.Reset(ctx, storeKey(fw.keyPrefix, key))
}

// Close closes the store if New created it. A store supplied by the caller stays open.
func (fw *FixedWindow) Close() error {
	if !fw.ownsStore {
		return nil
	}
	return fw.store.Close()
}

func (fw *FixedWindow) ownStore() { fw.ownsStore = true }

// ==========================================
// Sliding Window Counter Limiter
// ==========================================

// SlidingWindowCounterConfig holds the configuration for a SlidingWindowCounter limiter.
type SlidingWindowCounterConfig struct {
	// Limit is the maximum number of requests allowed per window.
	Limit int64

	// Window is the duration of the sliding window.
	Window time.Duration

	// Store is the storage backend. The caller closes it; the limiter's Close does not.
	Store store.Store

	// TTL is how long to keep state in storage (default: 2x window).
	TTL time.Duration

	// Hooks optionally receives lifecycle callbacks (allow, deny, error).
	Hooks Hooks

	// PolicyResolver optionally overrides Limit, Window, and TTL per key.
	PolicyResolver PolicyResolver

	// Name optionally namespaces this limiter's keys in Store. Limiters that share a store
	// and may see the same keys need distinct names, or they consume each other's quota.
	Name string
}

// SlidingWindowCounter implements the sliding window counter rate limiting algorithm.
type SlidingWindowCounter struct {
	keyPrefix      string
	limit          int64
	window         time.Duration
	store          store.Store
	ttl            time.Duration
	hooks          Hooks
	policyResolver PolicyResolver
	ownsStore      bool
}

// NewSlidingWindowCounter creates a new SlidingWindowCounter rate limiter.
func NewSlidingWindowCounter(cfg SlidingWindowCounterConfig) (*SlidingWindowCounter, error) {
	if cfg.Limit <= 0 || cfg.Window <= 0 || cfg.TTL < 0 || cfg.Store == nil {
		return nil, ErrInvalidConfig
	}
	prefix, err := keyPrefix(cfg.Name)
	if err != nil {
		return nil, err
	}

	ttl := cfg.TTL
	if ttl == 0 {
		ttl = defaultWindowTTL(cfg.Window)
	}

	return &SlidingWindowCounter{
		keyPrefix:      prefix,
		limit:          cfg.Limit,
		window:         cfg.Window,
		store:          cfg.Store,
		ttl:            ttl,
		hooks:          cfg.Hooks,
		policyResolver: cfg.PolicyResolver,
	}, nil
}

// Allow checks if a single request is allowed.
func (swc *SlidingWindowCounter) Allow(ctx context.Context, key string) (Result, error) {
	return swc.AllowN(ctx, key, 1)
}

// AllowN checks if n requests are allowed atomically.
func (swc *SlidingWindowCounter) AllowN(ctx context.Context, key string, n int64) (Result, error) {
	if err := validateAllowArgs(key, n); err != nil {
		return Result{}, err
	}

	limit, window, ttl := resolveWindowPolicy(ctx, swc.policyResolver, &swc.hooks, key, swc.limit, swc.window, swc.ttl)

	eval, err := swc.store.AllowSlidingWindowCounter(ctx, store.WindowRequest{
		Key: storeKey(swc.keyPrefix, key), Limit: limit, Window: window, Cost: n, TTL: ttl,
	})
	return swc.hooks.finish(ctx, key, limit, eval, err)
}

// Reset resets the rate limit for a key.
func (swc *SlidingWindowCounter) Reset(ctx context.Context, key string) error {
	if key == "" {
		return ErrInvalidKey
	}
	return swc.store.Reset(ctx, storeKey(swc.keyPrefix, key))
}

// Close closes the store if New created it. A store supplied by the caller stays open.
func (swc *SlidingWindowCounter) Close() error {
	if !swc.ownsStore {
		return nil
	}
	return swc.store.Close()
}

func (swc *SlidingWindowCounter) ownStore() { swc.ownsStore = true }

// ==========================================
// Sliding Window Log Limiter
// ==========================================

// SlidingWindowLogConfig holds the configuration for a SlidingWindowLog limiter.
type SlidingWindowLogConfig struct {
	// Limit is the maximum number of requests allowed per window.
	Limit int64

	// Window is the duration of the sliding window.
	Window time.Duration

	// Store is the storage backend. The caller closes it; the limiter's Close does not.
	Store store.Store

	// TTL is how long to keep state in storage (default: 2x window).
	TTL time.Duration

	// Hooks optionally receives lifecycle callbacks (allow, deny, error).
	Hooks Hooks

	// PolicyResolver optionally overrides Limit, Window, and TTL per key.
	PolicyResolver PolicyResolver

	// Name optionally namespaces this limiter's keys in Store. Limiters that share a store
	// and may see the same keys need distinct names, or they consume each other's quota.
	Name string
}

// SlidingWindowLog implements the sliding window log rate limiting algorithm.
type SlidingWindowLog struct {
	keyPrefix      string
	limit          int64
	window         time.Duration
	store          store.Store
	ttl            time.Duration
	hooks          Hooks
	policyResolver PolicyResolver
	ownsStore      bool
}

// NewSlidingWindowLog creates a new SlidingWindowLog rate limiter.
func NewSlidingWindowLog(cfg SlidingWindowLogConfig) (*SlidingWindowLog, error) {
	if cfg.Limit <= 0 || cfg.Window <= 0 || cfg.TTL < 0 || cfg.Store == nil {
		return nil, ErrInvalidConfig
	}
	prefix, err := keyPrefix(cfg.Name)
	if err != nil {
		return nil, err
	}

	ttl := cfg.TTL
	if ttl == 0 {
		ttl = defaultWindowTTL(cfg.Window)
	}

	return &SlidingWindowLog{
		keyPrefix:      prefix,
		limit:          cfg.Limit,
		window:         cfg.Window,
		store:          cfg.Store,
		ttl:            ttl,
		hooks:          cfg.Hooks,
		policyResolver: cfg.PolicyResolver,
	}, nil
}

// Allow checks if a single request is allowed.
func (sw *SlidingWindowLog) Allow(ctx context.Context, key string) (Result, error) {
	return sw.AllowN(ctx, key, 1)
}

// AllowN checks if n requests are allowed atomically.
func (sw *SlidingWindowLog) AllowN(ctx context.Context, key string, n int64) (Result, error) {
	if err := validateAllowArgs(key, n); err != nil {
		return Result{}, err
	}

	limit, window, ttl := resolveWindowPolicy(ctx, sw.policyResolver, &sw.hooks, key, sw.limit, sw.window, sw.ttl)

	eval, err := sw.store.AllowSlidingWindowLog(ctx, store.WindowRequest{
		Key: storeKey(sw.keyPrefix, key), Limit: limit, Window: window, Cost: n, TTL: ttl,
	})
	return sw.hooks.finish(ctx, key, limit, eval, err)
}

// Reset resets the rate limit for a key.
func (sw *SlidingWindowLog) Reset(ctx context.Context, key string) error {
	if key == "" {
		return ErrInvalidKey
	}
	return sw.store.Reset(ctx, storeKey(sw.keyPrefix, key))
}

// Close closes the store if New created it. A store supplied by the caller stays open.
func (sw *SlidingWindowLog) Close() error {
	if !sw.ownsStore {
		return nil
	}
	return sw.store.Close()
}

func (sw *SlidingWindowLog) ownStore() { sw.ownsStore = true }
