package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/bshome19/rateshield/internal/circuit"
	"github.com/bshome19/rateshield/internal/refill"
)

// ErrCircuitOpen is passed to OnFallback when traffic is diverted to the secondary
// store because the primary circuit breaker is open.
var ErrCircuitOpen = errors.New("circuit breaker open")

// FallbackStore wraps a primary store (e.g. Redis) and a secondary store (e.g. In-Memory).
// If the primary store encounters backend errors or goes down, an internal atomic circuit breaker
// trips and immediately diverts traffic to the secondary store without blocking on timeouts.
type FallbackStore struct {
	primary        Store
	secondary      Store
	onPrimaryError func(err error)
	onFallback     func(key string, err error)
	ignoreError    func(err error) bool
	scaleFactor    float64
	breaker        *circuit.Breaker
}

// FallbackConfig holds configuration for FallbackStore.
type FallbackConfig struct {
	// Primary is the store used while it is healthy. Required.
	Primary Store

	// Secondary serves requests while Primary is failing (default: a new Memory store).
	Secondary Store

	// OnPrimaryError is invoked when the primary store returns a non-ignored error.
	OnPrimaryError func(err error)

	// OnFallback is invoked whenever a request is served by the secondary store
	// (either due to a primary error or an open circuit breaker).
	OnFallback func(key string, err error)

	// IgnoreError optionally classifies errors that must NOT trip the circuit breaker
	// or divert traffic to the secondary store. context.Canceled is always ignored.
	// context.DeadlineExceeded still trips the breaker unless ignored here (callers passing
	// an already-expired context return early before hitting the breaker).
	IgnoreError func(err error) bool

	// FallbackScaleFactor optionally scales down Rate, Capacity, and Limit when serving
	// from the secondary store to avoid per-node limit amplification across N replicas
	// (e.g. 0.25 for a 4-node cluster). Zero means 1.0 (no scaling); otherwise it must be in (0, 1].
	// Scaled Capacity/Limit values are clamped to at least 1 so failover never blocks all traffic,
	// and EvalResult.Limit reports the scaled value so HTTP headers match enforcement.
	FallbackScaleFactor float64

	// FailureThreshold is the consecutive error count to trip the circuit (default: 5).
	FailureThreshold int64

	// SuccessThreshold is the consecutive successes in half-open state to reset (default: 2).
	SuccessThreshold int64

	// Cooldown is the duration to remain open before probing primary store (default: 5s).
	Cooldown time.Duration
}

// NewFallback creates a new FallbackStore equipped with an atomic circuit breaker.
// It returns an error if Primary is nil or FallbackScaleFactor is out of range.
func NewFallback(cfg FallbackConfig) (*FallbackStore, error) {
	if cfg.Primary == nil {
		return nil, errors.New("fallback store: Primary is required")
	}
	scale := cfg.FallbackScaleFactor
	if scale == 0 {
		scale = 1.0
	}
	if !(scale > 0 && scale <= 1) { // also rejects NaN
		return nil, fmt.Errorf("fallback store: FallbackScaleFactor %v must be greater than 0 and at most 1 "+
			"(e.g., 0.25 for 4 replicas)", scale)
	}

	sec := cfg.Secondary
	if sec == nil {
		sec = NewMemory()
	}

	cb := circuit.New(circuit.Config{
		FailureThreshold: cfg.FailureThreshold,
		SuccessThreshold: cfg.SuccessThreshold,
		Cooldown:         cfg.Cooldown,
	})

	return &FallbackStore{
		primary:        cfg.Primary,
		secondary:      sec,
		onPrimaryError: cfg.OnPrimaryError,
		onFallback:     cfg.OnFallback,
		ignoreError:    cfg.IgnoreError,
		scaleFactor:    scale,
		breaker:        cb,
	}, nil
}

// CircuitState represents the public state of FallbackStore's circuit breaker.
type CircuitState int

const (
	// CircuitClosed allows traffic to the primary store.
	CircuitClosed CircuitState = iota

	// CircuitOpen diverts traffic to the secondary store while cooling down.
	CircuitOpen

	// CircuitHalfOpen admits a single probe to test if the primary store has recovered.
	CircuitHalfOpen
)

// String returns the human-readable circuit state name.
func (s CircuitState) String() string {
	switch s {
	case CircuitClosed:
		return "CLOSED"
	case CircuitOpen:
		return "OPEN"
	case CircuitHalfOpen:
		return "HALF_OPEN"
	default:
		return "UNKNOWN"
	}
}

// BreakerState returns the current circuit breaker state without exposing internal/circuit.
func (fs *FallbackStore) BreakerState() CircuitState {
	switch fs.breaker.State() {
	case circuit.StateOpen:
		return CircuitOpen
	case circuit.StateHalfOpen:
		return CircuitHalfOpen
	default:
		return CircuitClosed
	}
}

// Breaker returns the internal circuit breaker instance.
//
// Deprecated: exposes an internal type that external callers cannot name; prefer BreakerState().
// Scheduled for removal in v1.0.0.
func (fs *FallbackStore) Breaker() *circuit.Breaker {
	return fs.breaker
}

func (fs *FallbackStore) shouldIgnoreError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	return fs.ignoreError != nil && fs.ignoreError(err)
}

func (fs *FallbackStore) handlePrimaryError(err error) {
	if err != nil && fs.onPrimaryError != nil {
		fs.onPrimaryError(err)
	}
}

func (fs *FallbackStore) handleFallback(key string, err error) {
	if fs.onFallback != nil {
		fs.onFallback(key, err)
	}
}

func (fs *FallbackStore) scaleInt64(v int64) int64 {
	if fs.scaleFactor >= 1.0 || v <= 0 {
		return v
	}
	scaled := int64(math.Floor(float64(v) * fs.scaleFactor))
	if scaled < 1 {
		return 1
	}
	return scaled
}

func (fs *FallbackStore) scaleFloat(v float64) float64 {
	if fs.scaleFactor >= 1.0 || v <= 0 {
		return v
	}
	scaled := v * fs.scaleFactor
	if scaled <= 0 || math.IsNaN(scaled) || math.IsInf(scaled, 0) {
		return v
	}
	return scaled
}

// allowPrimary calls fn with generation-scoped, panic-safe half-open probe release.
// It returns (res, handled, err): if handled is true, the caller should return (res, err) directly;
// otherwise the caller should fall back to the secondary store with err.
func (fs *FallbackStore) allowPrimary(fn func() (EvalResult, error)) (EvalResult, bool, error) {
	allowed, gen := fs.breaker.AllowWithGeneration()
	if !allowed {
		return EvalResult{}, false, ErrCircuitOpen
	}

	settled := false
	defer func() {
		if !settled {
			fs.breaker.ReleaseProbeGen(gen)
		}
	}()

	res, err := fn()
	if err == nil {
		settled = true
		fs.breaker.ReportSuccessGen(gen)
		return res, true, nil
	}
	if fs.shouldIgnoreError(err) {
		// defer releases any half-open probe slot for this generation without tripping the breaker.
		return EvalResult{}, true, err
	}
	settled = true
	fs.breaker.ReportFailureGen(gen)
	fs.handlePrimaryError(err)
	return EvalResult{}, false, err
}

func (fs *FallbackStore) Reset(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var firstErr error
	_, handled, err := fs.allowPrimary(func() (EvalResult, error) {
		return EvalResult{}, fs.primary.Reset(ctx, key)
	})
	if handled && err != nil {
		// Ignored error (e.g., context.Canceled): return immediately.
		return err
	}
	if !handled {
		fs.handleFallback(key, err)
		if !errors.Is(err, ErrCircuitOpen) {
			firstErr = err
		}
	}
	// Always reset secondary too — prevents stale counters surviving a Redis
	// outage+recovery cycle where the secondary accumulated state during the outage.
	if err := fs.secondary.Reset(ctx, key); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (fs *FallbackStore) AllowTokenBucket(ctx context.Context, key string, rate float64, capacity int64, n int64, ttl time.Duration) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	res, handled, fallbackErr := fs.allowPrimary(func() (EvalResult, error) {
		return fs.primary.AllowTokenBucket(ctx, key, rate, capacity, n, ttl)
	})
	if handled {
		return res, fallbackErr
	}
	fs.handleFallback(key, fallbackErr)
	if fs.scaleFactor < 1.0 {
		scaledCap := fs.scaleInt64(capacity)
		scaledRate := fs.scaleFloat(rate)
		if isValidPositiveRate(scaledRate) {
			// Capacity is floored at 1, so the scaled bucket may refill more slowly than the original.
			ttl = refill.TTL(ttl, scaledRate, scaledCap)
		}
		secRes, err := fs.secondary.AllowTokenBucket(ctx, key, scaledRate, scaledCap, n, ttl)
		if err == nil {
			secRes.Limit = scaledCap
		}
		return secRes, err
	}
	return fs.secondary.AllowTokenBucket(ctx, key, rate, capacity, n, ttl)
}

func (fs *FallbackStore) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	res, handled, fallbackErr := fs.allowPrimary(func() (EvalResult, error) {
		return fs.primary.AllowFixedWindow(ctx, key, limit, window, n, ttl)
	})
	if handled {
		return res, fallbackErr
	}
	fs.handleFallback(key, fallbackErr)
	if fs.scaleFactor < 1.0 {
		scaledLimit := fs.scaleInt64(limit)
		secRes, err := fs.secondary.AllowFixedWindow(ctx, key, scaledLimit, window, n, ttl)
		if err == nil {
			secRes.Limit = scaledLimit
		}
		return secRes, err
	}
	return fs.secondary.AllowFixedWindow(ctx, key, limit, window, n, ttl)
}

func (fs *FallbackStore) AllowSlidingWindowCounter(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	res, handled, fallbackErr := fs.allowPrimary(func() (EvalResult, error) {
		return fs.primary.AllowSlidingWindowCounter(ctx, key, limit, window, n, ttl)
	})
	if handled {
		return res, fallbackErr
	}
	fs.handleFallback(key, fallbackErr)
	if fs.scaleFactor < 1.0 {
		scaledLimit := fs.scaleInt64(limit)
		secRes, err := fs.secondary.AllowSlidingWindowCounter(ctx, key, scaledLimit, window, n, ttl)
		if err == nil {
			secRes.Limit = scaledLimit
		}
		return secRes, err
	}
	return fs.secondary.AllowSlidingWindowCounter(ctx, key, limit, window, n, ttl)
}

func (fs *FallbackStore) AllowSlidingWindowLog(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	res, handled, fallbackErr := fs.allowPrimary(func() (EvalResult, error) {
		return fs.primary.AllowSlidingWindowLog(ctx, key, limit, window, n, ttl)
	})
	if handled {
		return res, fallbackErr
	}
	fs.handleFallback(key, fallbackErr)
	if fs.scaleFactor < 1.0 {
		scaledLimit := fs.scaleInt64(limit)
		secRes, err := fs.secondary.AllowSlidingWindowLog(ctx, key, scaledLimit, window, n, ttl)
		if err == nil {
			secRes.Limit = scaledLimit
		}
		return secRes, err
	}
	return fs.secondary.AllowSlidingWindowLog(ctx, key, limit, window, n, ttl)
}

// Close closes both the primary and secondary stores.
func (fs *FallbackStore) Close() error {
	firstErr := fs.primary.Close()
	if err := fs.secondary.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}
