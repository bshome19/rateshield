package store

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/bshome19/rateshield/internal/circuit"
)

type errStore struct{}

func (e *errStore) Reset(ctx context.Context, key string) error {
	return errors.New("redis connection failed")
}
func (e *errStore) AllowTokenBucket(ctx context.Context, key string, rate float64, capacity int64, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}
func (e *errStore) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}
func (e *errStore) AllowSlidingWindowCounter(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}
func (e *errStore) AllowSlidingWindowLog(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}
func (e *errStore) Close() error {
	return nil
}

func TestFallbackStore_PrimaryErrorFallback(t *testing.T) {
	errCount := 0
	primary := &errStore{}
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	fb := NewFallback(FallbackConfig{
		Primary:   primary,
		Secondary: secondary,
		OnPrimaryError: func(err error) {
			errCount++
		},
	})

	ctx := context.Background()

	// Should fallback seamlessly to secondary in-memory store
	res, err := fb.AllowTokenBucket(ctx, "user1", 10, 10, 1, time.Minute)
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if !res.Allowed {
		t.Fatalf("expected request to be allowed on fallback")
	}

	if errCount == 0 {
		t.Fatalf("expected OnPrimaryError callback to be invoked")
	}

	// Test Reset fallback: primary is broken so Reset returns a primary error,
	// but the secondary store is still cleared (best-effort both-store reset).
	err = fb.Reset(ctx, "user1")
	_ = err // primary error is surfaced, not fatal

	// Test AllowFixedWindow fallback
	fwRes, err := fb.AllowFixedWindow(ctx, "fw_key", 5, time.Minute, 1, time.Minute)
	if err != nil || !fwRes.Allowed {
		t.Fatalf("unexpected fallback AllowFixedWindow: %v", err)
	}

	// Test AllowSlidingWindowCounter fallback
	swcRes, err := fb.AllowSlidingWindowCounter(ctx, "swc_key", 5, time.Minute, 1, time.Minute)
	if err != nil || !swcRes.Allowed {
		t.Fatalf("unexpected fallback AllowSlidingWindowCounter: %v", err)
	}

	// Test AllowSlidingWindowLog fallback
	swlRes, err := fb.AllowSlidingWindowLog(ctx, "swl_key", 5, time.Minute, 1, time.Minute)
	if err != nil || !swlRes.Allowed {
		t.Fatalf("unexpected fallback AllowSlidingWindowLog: %v", err)
	}

	_ = fb.Close()
}

func TestFallbackStore_CircuitBreakerTrips(t *testing.T) {
	errCount := 0
	primary := &errStore{}
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	fb := NewFallback(FallbackConfig{
		Primary:          primary,
		Secondary:        secondary,
		FailureThreshold: 2,
		Cooldown:         100 * time.Millisecond,
		OnPrimaryError: func(err error) {
			errCount++
		},
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()

	// 1st request -> fails on primary -> errCount=1
	_, _ = fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute)
	if errCount != 1 {
		t.Fatalf("expected errCount=1, got %d", errCount)
	}

	// 2nd request -> fails on primary -> trips circuit breaker to Open -> errCount=2
	_, _ = fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute)
	if errCount != 2 {
		t.Fatalf("expected errCount=2, got %d", errCount)
	}

	// 3rd request -> circuit breaker is OPEN! Primary is bypassed completely -> errCount stays 2!
	_, _ = fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute)
	if errCount != 2 {
		t.Fatalf("expected errCount to remain 2 because breaker is open, got %d", errCount)
	}

	// Reset while breaker is OPEN must bypass primary without calling errStore
	if err := fb.Reset(ctx, "u1"); err != nil {
		t.Fatalf("expected nil Reset error when breaker is open and secondary resets cleanly, got %v", err)
	}
	if errCount != 2 {
		t.Fatalf("expected primary Reset to be skipped while breaker is open, errCount=%d", errCount)
	}
}

type cancelOnCallStore struct {
	err error
}

func (c *cancelOnCallStore) Reset(ctx context.Context, key string) error { return c.err }
func (c *cancelOnCallStore) AllowTokenBucket(ctx context.Context, key string, rate float64, capacity int64, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, c.err
}
func (c *cancelOnCallStore) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, c.err
}
func (c *cancelOnCallStore) AllowSlidingWindowCounter(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, c.err
}
func (c *cancelOnCallStore) AllowSlidingWindowLog(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return EvalResult{}, c.err
}
func (c *cancelOnCallStore) Close() error { return nil }

func TestFallbackStore_FallbackScaleFactor(t *testing.T) {
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	var fallbackKeys []string
	fb := NewFallback(FallbackConfig{
		Primary:             &errStore{},
		Secondary:           secondary,
		FallbackScaleFactor: 0.25, // e.g., 4-pod cluster: 20 * 0.25 = 5 local limit
		OnFallback: func(key string, err error) {
			fallbackKeys = append(fallbackKeys, key)
		},
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()
	allowed := 0
	for i := 0; i < 10; i++ {
		res, err := fb.AllowFixedWindow(ctx, "scaled-user", 20, time.Minute, 1, time.Minute)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Limit != 5 {
			t.Fatalf("expected scaled EvalResult.Limit=5, got %d", res.Limit)
		}
		if res.Allowed {
			allowed++
		}
	}
	if allowed != 5 {
		t.Fatalf("expected scaled local limit of 5, got %d allowed", allowed)
	}
	if len(fallbackKeys) != 10 {
		t.Fatalf("expected OnFallback called 10 times, got %d", len(fallbackKeys))
	}

	// Small limit with fractional factor must floor to at least 1 (never 0).
	fbMin := NewFallback(FallbackConfig{
		Primary:             &errStore{},
		Secondary:           NewMemory(),
		FallbackScaleFactor: 0.5,
	})
	defer func() { _ = fbMin.Close() }()
	minRes, err := fbMin.AllowFixedWindow(ctx, "small-limit", 1, time.Minute, 1, time.Minute)
	if err != nil || !minRes.Allowed || minRes.Limit != 1 {
		t.Fatalf("expected minimum scaled limit=1 allowed, got res=%+v err=%v", minRes, err)
	}

	// NaN / Inf scale factors default safely to 1.0 (no scaling).
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -0.5, 2.0} {
		fbBad := NewFallback(FallbackConfig{
			Primary:             &errStore{},
			Secondary:           NewMemory(),
			FallbackScaleFactor: bad,
		})
		res, err := fbBad.AllowFixedWindow(ctx, "bad-scale", 4, time.Minute, 1, time.Minute)
		_ = fbBad.Close()
		if err != nil || !res.Allowed || res.Limit != 0 {
			t.Fatalf("scale %v expected unscaled fallback (Limit=0), got res=%+v err=%v", bad, res, err)
		}
	}
}

func TestFallbackStore_ContextCanceledDoesNotTripBreaker(t *testing.T) {
	primary := &cancelOnCallStore{err: context.Canceled}
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	fb := NewFallback(FallbackConfig{
		Primary:          primary,
		Secondary:        secondary,
		FailureThreshold: 1,
		Cooldown:         15 * time.Millisecond,
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()
	if _, err := fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if fb.Breaker().State() != circuit.StateClosed {
		t.Fatalf("context.Canceled must not trip breaker, got %v", fb.Breaker().State())
	}

	// Trip breaker with real error, wait for HalfOpen, then return context.Canceled:
	// probe slot must be released so subsequent real probe can still execute.
	primary.err = errors.New("redis down")
	_, _ = fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute)
	if fb.Breaker().State() != circuit.StateOpen {
		t.Fatalf("expected breaker OPEN after real error")
	}

	time.Sleep(25 * time.Millisecond)
	primary.err = context.Canceled
	if _, err := fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled in HALF_OPEN, got %v", err)
	}
	if fb.Breaker().State() != circuit.StateHalfOpen {
		t.Fatalf("expected breaker to stay HALF_OPEN, got %v", fb.Breaker().State())
	}

	primary.err = errors.New("still down")
	_, _ = fb.AllowTokenBucket(ctx, "u1", 10, 10, 1, time.Minute)
	if fb.Breaker().State() != circuit.StateOpen {
		t.Fatalf("expected probe slot released so next probe trips back to OPEN, got %v", fb.Breaker().State())
	}

	// context.DeadlineExceeded during primary call MUST still trip the breaker,
	// whereas an already-expired caller context returns early before hitting the breaker.
	fbTimeout := NewFallback(FallbackConfig{
		Primary:          &cancelOnCallStore{err: context.DeadlineExceeded},
		Secondary:        NewMemory(),
		FailureThreshold: 1,
	})
	defer func() { _ = fbTimeout.Close() }()
	expiredCtx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := fbTimeout.AllowFixedWindow(expiredCtx, "u1", 5, time.Minute, 1, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected expired caller ctx error, got %v", err)
	}
	if fbTimeout.Breaker().State() != circuit.StateClosed {
		t.Fatalf("already-expired caller ctx must not trip breaker")
	}
	if _, err := fbTimeout.AllowFixedWindow(ctx, "u1", 5, time.Minute, 1, time.Minute); err != nil {
		t.Fatalf("expected fallback on backend timeout, got %v", err)
	}
	if fbTimeout.Breaker().State() != circuit.StateOpen {
		t.Fatalf("backend context.DeadlineExceeded should trip breaker to OPEN")
	}
}

type panicOnceStore struct {
	panicNow bool
}

func (p *panicOnceStore) Reset(ctx context.Context, key string) error { return nil }
func (p *panicOnceStore) AllowTokenBucket(ctx context.Context, key string, rate float64, capacity int64, n int64, ttl time.Duration) (EvalResult, error) {
	if p.panicNow {
		panic("boom")
	}
	return EvalResult{Allowed: true}, nil
}
func (p *panicOnceStore) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return p.AllowTokenBucket(ctx, key, 1, limit, n, ttl)
}
func (p *panicOnceStore) AllowSlidingWindowCounter(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return p.AllowTokenBucket(ctx, key, 1, limit, n, ttl)
}
func (p *panicOnceStore) AllowSlidingWindowLog(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (EvalResult, error) {
	return p.AllowTokenBucket(ctx, key, 1, limit, n, ttl)
}
func (p *panicOnceStore) Close() error { return nil }

func TestFallbackStore_HalfOpenPanicReleasesProbe(t *testing.T) {
	primary := &panicOnceStore{}
	fb := NewFallback(FallbackConfig{
		Primary:          primary,
		Secondary:        NewMemory(),
		FailureThreshold: 1,
		SuccessThreshold: 1,
		Cooldown:         15 * time.Millisecond,
	})
	defer func() { _ = fb.Close() }()

	// Force open, then enter half-open and panic inside primary.
	fb.Breaker().ReportFailure()
	time.Sleep(25 * time.Millisecond)
	primary.panicNow = true

	func() {
		defer func() { _ = recover() }()
		_, _ = fb.AllowTokenBucket(context.Background(), "u1", 10, 10, 1, time.Minute)
	}()

	// Probe slot must have been released by defer so recovery succeeds.
	primary.panicNow = false
	res, err := fb.AllowTokenBucket(context.Background(), "u1", 10, 10, 1, time.Minute)
	if err != nil || !res.Allowed {
		t.Fatalf("expected retry probe to succeed after panic release, got res=%+v err=%v", res, err)
	}
	if fb.Breaker().State() != circuit.StateClosed {
		t.Fatalf("expected breaker CLOSED after recovery, got %v", fb.Breaker().State())
	}
}

func TestFallbackStore_NilPrimaryDoesNotScaleSecondary(t *testing.T) {
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	fb := NewFallback(FallbackConfig{
		Primary:             nil,
		Secondary:           secondary,
		FallbackScaleFactor: 0.25,
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()
	allowed := 0
	for i := 0; i < 6; i++ {
		res, err := fb.AllowFixedWindow(ctx, "no-primary", 4, time.Minute, 1, time.Minute)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Limit != 0 {
			t.Fatalf("expected unscaled EvalResult.Limit=0 when Primary is nil, got %d", res.Limit)
		}
		if res.Allowed {
			allowed++
		}
	}
	if allowed != 4 {
		t.Fatalf("expected full secondary limit 4 when Primary is nil, got %d allowed", allowed)
	}
	if fb.BreakerState() != CircuitClosed || fb.BreakerState().String() != "CLOSED" {
		t.Fatalf("expected CircuitClosed, got %v", fb.BreakerState())
	}
}

func TestFallbackStore_BreakerState(t *testing.T) {
	fb := NewFallback(FallbackConfig{
		Primary:          &errStore{},
		Secondary:        NewMemory(),
		FailureThreshold: 1,
		Cooldown:         20 * time.Millisecond,
	})
	defer func() { _ = fb.Close() }()

	if fb.BreakerState() != CircuitClosed {
		t.Fatalf("expected CLOSED initially, got %v", fb.BreakerState())
	}
	_, _ = fb.AllowFixedWindow(context.Background(), "k", 5, time.Minute, 1, time.Minute)
	if fb.BreakerState() != CircuitOpen || fb.BreakerState().String() != "OPEN" {
		t.Fatalf("expected OPEN after failure, got %v", fb.BreakerState())
	}
}
