package rateshield

import (
	"fmt"
	"time"

	"github.com/bshome19/rateshield/store"
)

// Algorithm represents the rate limiting algorithm type.
type Algorithm int

const (
	// TokenBucketAlgorithm uses the token bucket algorithm.
	TokenBucketAlgorithm Algorithm = iota

	// SlidingWindowAlgorithm uses the sliding window log algorithm.
	SlidingWindowAlgorithm

	// FixedWindowAlgorithm uses the fixed window algorithm.
	FixedWindowAlgorithm

	// SlidingWindowCounterAlgorithm uses the high-performance O(1) memory sliding window counter algorithm.
	SlidingWindowCounterAlgorithm
)

// Options holds the configuration for a rate limiter.
type Options struct {
	// Algorithm is the rate limiting algorithm to use.
	Algorithm Algorithm

	// Rate is the number of requests allowed per second (for token bucket).
	Rate float64

	// Capacity is the maximum burst size (for token bucket).
	Capacity int64

	// Limit is the maximum requests per window (for window-based algorithms).
	Limit int64

	// Window is the time window for window-based algorithms.
	Window time.Duration

	// Store is the storage backend.
	Store store.Store

	// TTL is how long to keep state in storage.
	TTL time.Duration

	// Hooks optionally receives lifecycle callbacks (allow, deny, error).
	// To also observe fallback transitions, wire Hooks.OnFallback into store.FallbackConfig.OnFallback.
	Hooks Hooks

	// PolicyResolver optionally overrides rate-limit parameters dynamically per key.
	PolicyResolver PolicyResolver

	// Name optionally namespaces this limiter's keys in Store.
	Name string

	// Record which With* options were applied so New can reject ones the algorithm ignores.
	rateSet, capacitySet, limitSet, windowSet bool
}

// Option is a function that configures Options.
type Option func(*Options)

// WithAlgorithm sets the rate limiting algorithm.
func WithAlgorithm(alg Algorithm) Option {
	return func(o *Options) {
		o.Algorithm = alg
	}
}

// WithName namespaces the limiter's keys in its store. Limiters that share a store and may see
// the same keys (e.g., a login limiter and an API limiter both keyed by IP) need distinct names,
// or they consume each other's quota. Names may contain letters, digits, '-', '_' and '.'.
// Changing a name starts its keys from a fresh quota.
func WithName(name string) Option {
	return func(o *Options) {
		o.Name = name
	}
}

// WithRate sets the token generation rate (tokens per second). Token bucket only.
func WithRate(rate float64) Option {
	return func(o *Options) {
		o.Rate = rate
		o.rateSet = true
	}
}

// WithCapacity sets the maximum burst size. Token bucket only.
func WithCapacity(capacity int64) Option {
	return func(o *Options) {
		o.Capacity = capacity
		o.capacitySet = true
	}
}

// WithLimit sets the maximum requests per window. Window-based algorithms only.
func WithLimit(limit int64) Option {
	return func(o *Options) {
		o.Limit = limit
		o.limitSet = true
	}
}

// WithWindow sets the time window for window-based algorithms.
func WithWindow(window time.Duration) Option {
	return func(o *Options) {
		o.Window = window
		o.windowSet = true
	}
}

// WithStore sets the storage backend. The caller closes it; the limiter's Close does not.
func WithStore(s store.Store) Option {
	return func(o *Options) {
		o.Store = s
	}
}

// WithTTL sets how long to keep state in storage.
func WithTTL(ttl time.Duration) Option {
	return func(o *Options) {
		o.TTL = ttl
	}
}

// WithHooks sets lifecycle observability callbacks on the limiter.
func WithHooks(h Hooks) Option {
	return func(o *Options) {
		o.Hooks = h
	}
}

// WithPolicyResolver sets a dynamic per-key / per-tenant quota resolver.
func WithPolicyResolver(resolver PolicyResolver) Option {
	return func(o *Options) {
		o.PolicyResolver = resolver
	}
}

// DefaultOptions returns the default options.
func DefaultOptions() *Options {
	return &Options{
		Algorithm: TokenBucketAlgorithm,
		Rate:      10,
		Capacity:  20,
		Limit:     100,
		Window:    time.Minute,
		TTL:       time.Hour,
	}
}

// Apply applies the given options to the Options struct.
func (o *Options) Apply(opts ...Option) {
	for _, opt := range opts {
		opt(o)
	}
}

// validate rejects options that the selected algorithm would silently ignore.
func (o *Options) validate() error {
	switch o.Algorithm {
	case TokenBucketAlgorithm:
		if o.limitSet || o.windowSet {
			return fmt.Errorf("%w: WithLimit and WithWindow do not apply to the token bucket algorithm; "+
				"use WithRate and WithCapacity, or select a window algorithm using WithAlgorithm", ErrInvalidConfig)
		}
	case FixedWindowAlgorithm, SlidingWindowAlgorithm, SlidingWindowCounterAlgorithm:
		if o.rateSet || o.capacitySet {
			return fmt.Errorf("%w: WithRate and WithCapacity apply only to the token bucket algorithm; "+
				"use WithLimit and WithWindow", ErrInvalidConfig)
		}
	default:
		return fmt.Errorf("%w: unknown algorithm %d", ErrInvalidConfig, o.Algorithm)
	}
	return nil
}

// New creates a new Limiter configured with the provided functional options.
// If no storage backend is specified via WithStore, an in-memory store is created, and the limiter's
// Close closes it.
// Options that the selected algorithm does not use are rejected with ErrInvalidConfig.
// How requests are keyed and what happens when the store fails are set on the HTTP middleware config.
func New(opts ...Option) (Limiter, error) {
	o := DefaultOptions()
	o.Apply(opts...)

	if err := o.validate(); err != nil {
		return nil, err
	}

	s := o.Store
	if s == nil {
		s = store.NewMemory()
	}

	lim, err := newLimiter(o, s)
	if err != nil {
		if o.Store == nil {
			_ = s.Close() // stop the cleanup goroutine of the store created above
		}
		return nil, err
	}
	if o.Store == nil {
		lim.ownStore()
	}
	return lim, nil
}

// storeOwner is implemented by the built-in limiters. After ownStore, Close closes the store.
type storeOwner interface {
	Limiter
	ownStore()
}

func newLimiter(o *Options, s store.Store) (storeOwner, error) {
	switch o.Algorithm {
	case TokenBucketAlgorithm:
		return NewTokenBucket(TokenBucketConfig{
			Name:           o.Name,
			Rate:           o.Rate,
			Capacity:       o.Capacity,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	case FixedWindowAlgorithm:
		return NewFixedWindow(FixedWindowConfig{
			Name:           o.Name,
			Limit:          o.Limit,
			Window:         o.Window,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	case SlidingWindowAlgorithm:
		return NewSlidingWindow(SlidingWindowConfig{
			Name:           o.Name,
			Limit:          o.Limit,
			Window:         o.Window,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	case SlidingWindowCounterAlgorithm:
		return NewSlidingWindowCounter(SlidingWindowCounterConfig{
			Name:           o.Name,
			Limit:          o.Limit,
			Window:         o.Window,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	default:
		return nil, ErrInvalidConfig
	}
}
