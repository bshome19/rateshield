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

	// SlidingWindowLogAlgorithm uses the sliding window log algorithm.
	SlidingWindowLogAlgorithm

	// FixedWindowAlgorithm uses the fixed window algorithm.
	FixedWindowAlgorithm

	// SlidingWindowCounterAlgorithm uses the high-performance O(1) memory sliding window counter algorithm.
	SlidingWindowCounterAlgorithm
)

// options holds the configuration New builds a limiter from.
type options struct {
	algorithm      Algorithm
	rate           float64
	capacity       int64
	limit          int64
	window         time.Duration
	store          store.Store
	ttl            time.Duration
	hooks          Hooks
	policyResolver PolicyResolver
	name           string

	// Record which With* options were applied so New can reject ones the algorithm ignores.
	rateSet, capacitySet, limitSet, windowSet bool
}

// Option configures a limiter created by New.
type Option func(*options)

// WithAlgorithm sets the rate limiting algorithm.
func WithAlgorithm(alg Algorithm) Option {
	return func(o *options) {
		o.algorithm = alg
	}
}

// WithName namespaces the limiter's keys in its store. Limiters that share a store and may see
// the same keys (e.g., a login limiter and an API limiter both keyed by IP) need distinct names,
// or they consume each other's quota. Names may contain letters, digits, '-', '_' and '.'.
// Changing a name starts its keys from a fresh quota. Name every limiter that shares a store: one without
// a name uses keys as they are, so a client that can choose its key could imitate a named limiter's.
func WithName(name string) Option {
	return func(o *options) {
		o.name = name
	}
}

// WithRate sets the token generation rate (tokens per second). Token bucket only.
func WithRate(rate float64) Option {
	return func(o *options) {
		o.rate = rate
		o.rateSet = true
	}
}

// WithCapacity sets the maximum burst size. Token bucket only.
func WithCapacity(capacity int64) Option {
	return func(o *options) {
		o.capacity = capacity
		o.capacitySet = true
	}
}

// WithLimit sets the maximum requests per window. Window-based algorithms only.
func WithLimit(limit int64) Option {
	return func(o *options) {
		o.limit = limit
		o.limitSet = true
	}
}

// WithWindow sets the time window for window-based algorithms.
func WithWindow(window time.Duration) Option {
	return func(o *options) {
		o.window = window
		o.windowSet = true
	}
}

// WithStore sets the storage backend. The caller closes it; the limiter's Close does not.
func WithStore(s store.Store) Option {
	return func(o *options) {
		o.store = s
	}
}

// WithTTL sets how long to keep state in storage.
func WithTTL(ttl time.Duration) Option {
	return func(o *options) {
		o.ttl = ttl
	}
}

// WithHooks sets lifecycle observability callbacks on the limiter.
func WithHooks(h Hooks) Option {
	return func(o *options) {
		o.hooks = h
	}
}

// WithPolicyResolver sets a dynamic per-key / per-tenant quota resolver.
func WithPolicyResolver(resolver PolicyResolver) Option {
	return func(o *options) {
		o.policyResolver = resolver
	}
}

func defaultOptions() *options {
	return &options{
		algorithm: TokenBucketAlgorithm,
		rate:      10,
		capacity:  20,
		limit:     100,
		window:    time.Minute,
		ttl:       time.Hour,
	}
}

// validate rejects options that the selected algorithm would silently ignore.
func (o *options) validate() error {
	switch o.algorithm {
	case TokenBucketAlgorithm:
		if o.limitSet || o.windowSet {
			return fmt.Errorf("%w: WithLimit and WithWindow do not apply to the token bucket algorithm; "+
				"use WithRate and WithCapacity, or select a window algorithm using WithAlgorithm", ErrInvalidConfig)
		}
	case FixedWindowAlgorithm, SlidingWindowLogAlgorithm, SlidingWindowCounterAlgorithm:
		if o.rateSet || o.capacitySet {
			return fmt.Errorf("%w: WithRate and WithCapacity apply only to the token bucket algorithm; "+
				"use WithLimit and WithWindow", ErrInvalidConfig)
		}
	default:
		return fmt.Errorf("%w: unknown algorithm %d", ErrInvalidConfig, o.algorithm)
	}
	return nil
}

// New creates a new Limiter configured with the provided functional options.
// If no storage backend is specified via WithStore, an in-memory store is created, and the limiter's
// Close closes it.
// Options that the selected algorithm does not use are rejected with ErrInvalidConfig.
// How requests are keyed and what happens when the store fails are set on the HTTP middleware config.
func New(opts ...Option) (Limiter, error) {
	o := defaultOptions()
	for _, opt := range opts {
		opt(o)
	}

	if err := o.validate(); err != nil {
		return nil, err
	}

	s := o.store
	if s == nil {
		s = store.NewMemory()
	}

	lim, err := newLimiter(o, s)
	if err != nil {
		if o.store == nil {
			_ = s.Close() // stop the cleanup goroutine of the store created above
		}
		return nil, err
	}
	if o.store == nil {
		lim.ownStore()
	}
	return lim, nil
}

// storeOwner is implemented by the built-in limiters. After ownStore, Close closes the store.
type storeOwner interface {
	Limiter
	ownStore()
}

func newLimiter(o *options, s store.Store) (storeOwner, error) {
	switch o.algorithm {
	case TokenBucketAlgorithm:
		return NewTokenBucket(TokenBucketConfig{
			Name:           o.name,
			Rate:           o.rate,
			Capacity:       o.capacity,
			Store:          s,
			TTL:            o.ttl,
			Hooks:          o.hooks,
			PolicyResolver: o.policyResolver,
		})
	case FixedWindowAlgorithm:
		return NewFixedWindow(FixedWindowConfig{
			Name:           o.name,
			Limit:          o.limit,
			Window:         o.window,
			Store:          s,
			TTL:            o.ttl,
			Hooks:          o.hooks,
			PolicyResolver: o.policyResolver,
		})
	case SlidingWindowLogAlgorithm:
		return NewSlidingWindowLog(SlidingWindowLogConfig{
			Name:           o.name,
			Limit:          o.limit,
			Window:         o.window,
			Store:          s,
			TTL:            o.ttl,
			Hooks:          o.hooks,
			PolicyResolver: o.policyResolver,
		})
	case SlidingWindowCounterAlgorithm:
		return NewSlidingWindowCounter(SlidingWindowCounterConfig{
			Name:           o.name,
			Limit:          o.limit,
			Window:         o.window,
			Store:          s,
			TTL:            o.ttl,
			Hooks:          o.hooks,
			PolicyResolver: o.policyResolver,
		})
	default:
		return nil, ErrInvalidConfig
	}
}
