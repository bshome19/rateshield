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

// ErrCircuitOpen means the primary store was skipped because the circuit breaker is open. It is passed
// to OnFallback, and returned by the store from FallbackStore.PrimaryOnly.
var ErrCircuitOpen = errors.New("circuit breaker open")

// FallbackStore wraps a primary store (e.g. Redis) and a secondary store (e.g. In-Memory).
// If the primary store encounters backend errors or goes down, an internal atomic circuit breaker
// trips and immediately diverts traffic to the secondary store without blocking on timeouts.
//
// A failing primary is not reported as an error, so FailClosed has no effect on a limiter that uses a
// FallbackStore directly. Give limiters that must fail closed the store from PrimaryOnly.
type FallbackStore struct {
	primary        Store
	secondary      Store
	onPrimaryError func(ctx context.Context, err error)
	onFallback     func(ctx context.Context, key string, err error)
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
	OnPrimaryError func(ctx context.Context, err error)

	// OnFallback is invoked whenever a request is served by the secondary store
	// (either due to a primary error or an open circuit breaker).
	OnFallback func(ctx context.Context, key string, err error)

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

	// FailureRate optionally also trips the circuit when at least this fraction of the primary's calls
	// fails, such as 0.2 for 20%. Set it for partial outages, where some calls keep succeeding and
	// FailureThreshold is never reached, for example when one Redis Cluster node is down or Redis is
	// overloaded. For a cluster, choose a rate below the share of keys that one node holds. Zero, the
	// default, turns it off; otherwise it must be in (0, 1].
	//
	// The rate is measured over 10-second periods and needs at least 20 calls in one, so it has no effect
	// on a store with less traffic. While the circuit is open, all requests use Secondary, including those
	// the primary could have served. If the problem continues, the circuit closes and opens repeatedly.
	FailureRate float64

	// SuccessThreshold is the consecutive successes in half-open state to reset (default: 2).
	SuccessThreshold int64

	// Cooldown is the duration to remain open before probing primary store (default: 5s).
	Cooldown time.Duration
}

// NewFallback creates a new FallbackStore equipped with an atomic circuit breaker.
// It returns an error if Primary is nil, or FallbackScaleFactor or FailureRate is out of range.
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
	if !(cfg.FailureRate >= 0 && cfg.FailureRate <= 1) { // also rejects NaN
		return nil, fmt.Errorf("fallback store: FailureRate %v must be between 0 and 1 (e.g., 0.2 for 20%%)", cfg.FailureRate)
	}

	sec := cfg.Secondary
	if sec == nil {
		sec = NewMemory()
	}

	cb := circuit.New(circuit.Config{
		FailureThreshold: cfg.FailureThreshold,
		FailureRate:      cfg.FailureRate,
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

func (fs *FallbackStore) handlePrimaryError(ctx context.Context, err error) {
	if err != nil && fs.onPrimaryError != nil {
		fs.onPrimaryError(ctx, err)
	}
}

func (fs *FallbackStore) handleFallback(ctx context.Context, key string, err error) {
	if fs.onFallback != nil {
		fs.onFallback(ctx, key, err)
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
func (fs *FallbackStore) allowPrimary(ctx context.Context, fn func() (EvalResult, error)) (EvalResult, bool, error) {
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
	fs.handlePrimaryError(ctx, err)
	return EvalResult{}, false, err
}

// Reset clears key in both stores. It returns the first error, but still tries the secondary store if the
// primary fails.
func (fs *FallbackStore) Reset(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var firstErr error
	_, handled, err := fs.allowPrimary(ctx, func() (EvalResult, error) {
		return EvalResult{}, fs.primary.Reset(ctx, key)
	})
	if handled && err != nil {
		// Ignored error (e.g., context.Canceled): return immediately.
		return err
	}
	if !handled {
		fs.handleFallback(ctx, key, err)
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

// AllowTokenBucket evaluates req on the primary store, or on the secondary while the primary is failing.
func (fs *FallbackStore) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost // a caller mistake must not trip the breaker
	}
	res, handled, fallbackErr := fs.allowPrimary(ctx, func() (EvalResult, error) {
		return fs.primary.AllowTokenBucket(ctx, req)
	})
	if handled {
		return res, fallbackErr
	}
	fs.handleFallback(ctx, req.Key, fallbackErr)
	if fs.scaleFactor >= 1.0 {
		return fs.secondary.AllowTokenBucket(ctx, req)
	}
	req.Capacity = fs.scaleInt64(req.Capacity)
	req.Rate = fs.scaleFloat(req.Rate)
	if isValidPositiveRate(req.Rate) {
		// Capacity is floored at 1, so the scaled bucket may refill more slowly than the original.
		req.TTL = refill.TTL(req.TTL, req.Rate, req.Capacity)
	}
	secRes, err := fs.secondary.AllowTokenBucket(ctx, req)
	if err == nil {
		secRes.Limit = req.Capacity
	}
	return secRes, err
}

// AllowFixedWindow evaluates req on the primary store, or on the secondary while the primary is failing.
func (fs *FallbackStore) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return fs.allowWindow(ctx, req, Store.AllowFixedWindow)
}

// AllowSlidingWindowCounter evaluates req on the primary store, or on the secondary while the primary is failing.
func (fs *FallbackStore) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return fs.allowWindow(ctx, req, Store.AllowSlidingWindowCounter)
}

// AllowSlidingWindowLog evaluates req on the primary store, or on the secondary while the primary is failing.
func (fs *FallbackStore) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return fs.allowWindow(ctx, req, Store.AllowSlidingWindowLog)
}

func (fs *FallbackStore) allowWindow(ctx context.Context, req WindowRequest, allow func(Store, context.Context, WindowRequest) (EvalResult, error)) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	res, handled, fallbackErr := fs.allowPrimary(ctx, func() (EvalResult, error) {
		return allow(fs.primary, ctx, req)
	})
	if handled {
		return res, fallbackErr
	}
	fs.handleFallback(ctx, req.Key, fallbackErr)
	if fs.scaleFactor >= 1.0 {
		return allow(fs.secondary, ctx, req)
	}
	req.Limit = fs.scaleInt64(req.Limit)
	secRes, err := allow(fs.secondary, ctx, req)
	if err == nil {
		secRes.Limit = req.Limit
	}
	return secRes, err
}

// PrimaryOnly returns a store that shares fs's primary store and circuit breaker but never uses the
// secondary. While the primary is failing it returns an error, so the limiter's FailStrategy applies.
//
// Use it with FailClosed for endpoints that must not be served without a shared count, such as login,
// while other endpoints use fs itself. Once the breaker is open, requests fail immediately with
// ErrCircuitOpen instead of waiting for the primary to time out. OnPrimaryError is called for its
// failures too, but OnFallback is not.
//
// Reset clears a key only in the primary. Close does nothing: close fs instead.
func (fs *FallbackStore) PrimaryOnly() Store {
	return primaryOnly{fs}
}

type primaryOnly struct{ fs *FallbackStore }

func (p primaryOnly) Reset(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, _, err := p.fs.allowPrimary(ctx, func() (EvalResult, error) {
		return EvalResult{}, p.fs.primary.Reset(ctx, key)
	})
	return err
}

func (p primaryOnly) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	res, _, err := p.fs.allowPrimary(ctx, func() (EvalResult, error) {
		return p.fs.primary.AllowTokenBucket(ctx, req)
	})
	return res, err
}

func (p primaryOnly) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return p.allowWindow(ctx, req, Store.AllowFixedWindow)
}

func (p primaryOnly) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return p.allowWindow(ctx, req, Store.AllowSlidingWindowCounter)
}

func (p primaryOnly) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return p.allowWindow(ctx, req, Store.AllowSlidingWindowLog)
}

func (p primaryOnly) allowWindow(ctx context.Context, req WindowRequest, allow func(Store, context.Context, WindowRequest) (EvalResult, error)) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	res, _, err := p.fs.allowPrimary(ctx, func() (EvalResult, error) {
		return allow(p.fs.primary, ctx, req)
	})
	return res, err
}

func (p primaryOnly) Close() error { return nil }

// Unwrap lets rateshield.NewMulti see that p and the FallbackStore it came from share their counts.
func (p primaryOnly) Unwrap() Store { return p.fs }

// Close closes both the primary and secondary stores.
func (fs *FallbackStore) Close() error {
	firstErr := fs.primary.Close()
	if err := fs.secondary.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}
