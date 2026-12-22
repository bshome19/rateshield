package rateshield

import (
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

	// KeyExtractor is a middleware-layer option stored on Options for callers that share
	// configuration with HTTP adapters. It is NOT consumed by New().
	KeyExtractor KeyExtractor

	// FailStrategy is a middleware-layer option stored on Options (default: FailOpen).
	// It is NOT consumed by New(); pass it to middleware.Config (or Gin/Fiber/Echo/Chi configs).
	// FailOpen prioritizes general availability; auth, login, OTP, and payment endpoints
	// should explicitly configure FailClosed.
	FailStrategy FailStrategy

	// Hooks optionally receives lifecycle callbacks (allow, deny, error).
	// To also observe fallback transitions, wire Hooks.OnFallback into store.FallbackConfig.OnFallback.
	Hooks Hooks

	// PolicyResolver optionally overrides rate-limit parameters dynamically per key.
	PolicyResolver PolicyResolver
}

// Option is a function that configures Options.
type Option func(*Options)

// WithAlgorithm sets the rate limiting algorithm.
func WithAlgorithm(alg Algorithm) Option {
	return func(o *Options) {
		o.Algorithm = alg
	}
}

// WithRate sets the token generation rate (tokens per second).
func WithRate(rate float64) Option {
	return func(o *Options) {
		o.Rate = rate
	}
}

// WithCapacity sets the maximum burst size.
func WithCapacity(capacity int64) Option {
	return func(o *Options) {
		o.Capacity = capacity
	}
}

// WithLimit sets the maximum requests per window.
func WithLimit(limit int64) Option {
	return func(o *Options) {
		o.Limit = limit
	}
}

// WithWindow sets the time window for window-based algorithms.
func WithWindow(window time.Duration) Option {
	return func(o *Options) {
		o.Window = window
	}
}

// WithStore sets the storage backend.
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

// WithKeyExtractor sets KeyExtractor on Options for middleware-layer consumption.
// It is NOT consumed by New().
func WithKeyExtractor(ke KeyExtractor) Option {
	return func(o *Options) {
		o.KeyExtractor = ke
	}
}

// WithFailStrategy sets FailStrategy on Options for middleware-layer consumption.
// It is NOT consumed by New(); configure FailStrategy on your HTTP middleware config.
// FailOpen favors general availability; security-sensitive endpoints such as
// auth, login, OTP, and payment routes should explicitly configure FailClosed.
func WithFailStrategy(strategy FailStrategy) Option {
	return func(o *Options) {
		o.FailStrategy = strategy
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
		Algorithm:    TokenBucketAlgorithm,
		Rate:         10,
		Capacity:     20,
		Limit:        100,
		Window:       time.Minute,
		TTL:          time.Hour,
		FailStrategy: FailOpen,
	}
}

// Apply applies the given options to the Options struct.
func (o *Options) Apply(opts ...Option) {
	for _, opt := range opts {
		opt(o)
	}
}

// New creates a new Limiter configured with the provided functional options.
// If no storage backend is specified via WithStore, a high-performance in-memory store is created automatically.
// Middleware-only options (WithKeyExtractor, WithFailStrategy) are not consumed by New().
func New(opts ...Option) (Limiter, error) {
	o := DefaultOptions()
	o.Apply(opts...)

	s := o.Store
	if s == nil {
		s = store.NewMemory()
	}

	switch o.Algorithm {
	case TokenBucketAlgorithm:
		return NewTokenBucket(TokenBucketConfig{
			Rate:           o.Rate,
			Capacity:       o.Capacity,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	case FixedWindowAlgorithm:
		return NewFixedWindow(FixedWindowConfig{
			Limit:          o.Limit,
			Window:         o.Window,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	case SlidingWindowAlgorithm:
		return NewSlidingWindow(SlidingWindowConfig{
			Limit:          o.Limit,
			Window:         o.Window,
			Store:          s,
			TTL:            o.TTL,
			Hooks:          o.Hooks,
			PolicyResolver: o.PolicyResolver,
		})
	case SlidingWindowCounterAlgorithm:
		return NewSlidingWindowCounter(SlidingWindowCounterConfig{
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
