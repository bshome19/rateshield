package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/bshome19/rateshield/internal/circuit"
)

type errStore struct{}

func (e *errStore) Reset(ctx context.Context, key string) error {
	return errors.New("redis connection failed")
}

func (e *errStore) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}

func (e *errStore) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}

func (e *errStore) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return EvalResult{}, errors.New("redis connection failed")
}

func (e *errStore) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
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

	fb := mustFallback(t, FallbackConfig{
		Primary:   primary,
		Secondary: secondary,
		OnPrimaryError: func(_ context.Context, err error) {
			errCount++
		},
	})

	ctx := context.Background()

	// Should fallback seamlessly to secondary in-memory store
	res, err := fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "user1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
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
	fwRes, err := fb.AllowFixedWindow(ctx, WindowRequest{Key: "fw_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil || !fwRes.Allowed {
		t.Fatalf("unexpected fallback AllowFixedWindow: %v", err)
	}

	// Test AllowSlidingWindowCounter fallback
	swcRes, err := fb.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "swc_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil || !swcRes.Allowed {
		t.Fatalf("unexpected fallback AllowSlidingWindowCounter: %v", err)
	}

	// Test AllowSlidingWindowLog fallback
	swlRes, err := fb.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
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

	fb := mustFallback(t, FallbackConfig{
		Primary:          primary,
		Secondary:        secondary,
		FailureThreshold: 2,
		Cooldown:         100 * time.Millisecond,
		OnPrimaryError: func(_ context.Context, err error) {
			errCount++
		},
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()

	// 1st request -> fails on primary -> errCount=1
	_, _ = fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
	if errCount != 1 {
		t.Fatalf("expected errCount=1, got %d", errCount)
	}

	// 2nd request -> fails on primary -> trips circuit breaker to Open -> errCount=2
	_, _ = fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
	if errCount != 2 {
		t.Fatalf("expected errCount=2, got %d", errCount)
	}

	// 3rd request -> circuit breaker is OPEN! Primary is bypassed completely -> errCount stays 2!
	_, _ = fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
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

func (c *cancelOnCallStore) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	return EvalResult{}, c.err
}

func (c *cancelOnCallStore) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return EvalResult{}, c.err
}

func (c *cancelOnCallStore) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return EvalResult{}, c.err
}

func (c *cancelOnCallStore) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return EvalResult{}, c.err
}

func (c *cancelOnCallStore) Close() error { return nil }

func TestFallbackStore_FallbackScaleFactor(t *testing.T) {
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	var fallbackKeys []string
	fb := mustFallback(t, FallbackConfig{
		Primary:             &errStore{},
		Secondary:           secondary,
		FallbackScaleFactor: 0.25, // e.g., 4-pod cluster: 20 * 0.25 = 5 local limit
		OnFallback: func(_ context.Context, key string, err error) {
			fallbackKeys = append(fallbackKeys, key)
		},
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()
	allowed := 0
	for i := 0; i < 10; i++ {
		res, err := fb.AllowFixedWindow(ctx, WindowRequest{Key: "scaled-user", Limit: 20, Window: time.Minute, Cost: 1, TTL: time.Minute})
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
	fbMin := mustFallback(t, FallbackConfig{
		Primary:             &errStore{},
		Secondary:           NewMemory(),
		FallbackScaleFactor: 0.5,
	})
	defer func() { _ = fbMin.Close() }()
	minRes, err := fbMin.AllowFixedWindow(ctx, WindowRequest{Key: "small-limit", Limit: 1, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil || !minRes.Allowed || minRes.Limit != 1 {
		t.Fatalf("expected minimum scaled limit=1 allowed, got res=%+v err=%v", minRes, err)
	}
}

func TestFallbackStore_ContextCanceledDoesNotTripBreaker(t *testing.T) {
	primary := &cancelOnCallStore{err: context.Canceled}
	secondary := NewMemory()
	defer func() { _ = secondary.Close() }()

	fb := mustFallback(t, FallbackConfig{
		Primary:          primary,
		Secondary:        secondary,
		FailureThreshold: 1,
		Cooldown:         15 * time.Millisecond,
	})
	defer func() { _ = fb.Close() }()

	ctx := context.Background()
	if _, err := fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if fb.Breaker().State() != circuit.StateClosed {
		t.Fatalf("context.Canceled must not trip breaker, got %v", fb.Breaker().State())
	}

	// Trip breaker with real error, wait for HalfOpen, then return context.Canceled:
	// probe slot must be released so subsequent real probe can still execute.
	primary.err = errors.New("redis down")
	_, _ = fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
	if fb.Breaker().State() != circuit.StateOpen {
		t.Fatalf("expected breaker OPEN after real error")
	}

	time.Sleep(25 * time.Millisecond)
	primary.err = context.Canceled
	if _, err := fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled in HALF_OPEN, got %v", err)
	}
	if fb.Breaker().State() != circuit.StateHalfOpen {
		t.Fatalf("expected breaker to stay HALF_OPEN, got %v", fb.Breaker().State())
	}

	primary.err = errors.New("still down")
	_, _ = fb.AllowTokenBucket(ctx, TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
	if fb.Breaker().State() != circuit.StateOpen {
		t.Fatalf("expected probe slot released so next probe trips back to OPEN, got %v", fb.Breaker().State())
	}

	// context.DeadlineExceeded during primary call MUST still trip the breaker,
	// whereas an already-expired caller context returns early before hitting the breaker.
	fbTimeout := mustFallback(t, FallbackConfig{
		Primary:          &cancelOnCallStore{err: context.DeadlineExceeded},
		Secondary:        NewMemory(),
		FailureThreshold: 1,
	})
	defer func() { _ = fbTimeout.Close() }()
	expiredCtx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := fbTimeout.AllowFixedWindow(expiredCtx, WindowRequest{Key: "u1", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected expired caller ctx error, got %v", err)
	}
	if fbTimeout.Breaker().State() != circuit.StateClosed {
		t.Fatalf("already-expired caller ctx must not trip breaker")
	}
	if _, err := fbTimeout.AllowFixedWindow(ctx, WindowRequest{Key: "u1", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil {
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

func (p *panicOnceStore) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	if p.panicNow {
		panic("boom")
	}
	return EvalResult{Allowed: true}, nil
}

func (p *panicOnceStore) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return p.AllowTokenBucket(ctx, TokenBucketRequest{Key: req.Key})
}

func (p *panicOnceStore) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return p.AllowTokenBucket(ctx, TokenBucketRequest{Key: req.Key})
}

func (p *panicOnceStore) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
	return p.AllowTokenBucket(ctx, TokenBucketRequest{Key: req.Key})
}

func (p *panicOnceStore) Close() error { return nil }

func TestFallbackStore_HalfOpenPanicReleasesProbe(t *testing.T) {
	primary := &panicOnceStore{}
	fb := mustFallback(t, FallbackConfig{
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
		_, _ = fb.AllowTokenBucket(context.Background(), TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
	}()

	// Probe slot must have been released by defer so recovery succeeds.
	primary.panicNow = false
	res, err := fb.AllowTokenBucket(context.Background(), TokenBucketRequest{Key: "u1", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute})
	if err != nil || !res.Allowed {
		t.Fatalf("expected retry probe to succeed after panic release, got res=%+v err=%v", res, err)
	}
	if fb.Breaker().State() != circuit.StateClosed {
		t.Fatalf("expected breaker CLOSED after recovery, got %v", fb.Breaker().State())
	}
}

func TestNewFallback_RejectsInvalidConfig(t *testing.T) {
	before := runtime.NumGoroutine()
	if fb, err := NewFallback(FallbackConfig{}); err == nil || fb != nil {
		t.Errorf("nil Primary: got (%v, %v), want an error", fb, err)
	}
	for _, scale := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -0.5, 1.01, 4} {
		if fb, err := NewFallback(FallbackConfig{Primary: &errStore{}, FallbackScaleFactor: scale}); err == nil || fb != nil {
			t.Errorf("scale %v: got (%v, %v), want an error", scale, fb, err)
		}
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("goroutines grew from %d to %d: a rejected config started a Memory store", before, after)
	}
	for _, scale := range []float64{0, 0.25, 1} {
		fb, err := NewFallback(FallbackConfig{Primary: &errStore{}, FallbackScaleFactor: scale})
		if err != nil {
			t.Fatalf("scale %v rejected: %v", scale, err)
		}
		_ = fb.Close()
	}
}

func mustFallback(t *testing.T, cfg FallbackConfig) *FallbackStore {
	t.Helper()
	fb, err := NewFallback(cfg)
	if err != nil {
		t.Fatalf("NewFallback: %v", err)
	}
	return fb
}

func TestFallbackStore_BreakerState(t *testing.T) {
	fb := mustFallback(t, FallbackConfig{
		Primary:          &errStore{},
		Secondary:        NewMemory(),
		FailureThreshold: 1,
		Cooldown:         20 * time.Millisecond,
	})
	defer func() { _ = fb.Close() }()

	if fb.BreakerState() != CircuitClosed {
		t.Fatalf("expected CLOSED initially, got %v", fb.BreakerState())
	}
	_, _ = fb.AllowFixedWindow(context.Background(), WindowRequest{Key: "k", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if fb.BreakerState() != CircuitOpen || fb.BreakerState().String() != "OPEN" {
		t.Fatalf("expected OPEN after failure, got %v", fb.BreakerState())
	}
}

// methodStore records which method was called and with what.
type methodStore struct {
	errStore
	err    error
	method string
	tb     TokenBucketRequest
	win    WindowRequest
}

func (s *methodStore) AllowTokenBucket(_ context.Context, req TokenBucketRequest) (EvalResult, error) {
	s.method, s.tb = "tb", req
	return EvalResult{Allowed: true}, s.err
}

func (s *methodStore) AllowFixedWindow(_ context.Context, req WindowRequest) (EvalResult, error) {
	s.method, s.win = "fw", req
	return EvalResult{Allowed: true}, s.err
}

func (s *methodStore) AllowSlidingWindowCounter(_ context.Context, req WindowRequest) (EvalResult, error) {
	s.method, s.win = "swc", req
	return EvalResult{Allowed: true}, s.err
}

func (s *methodStore) AllowSlidingWindowLog(_ context.Context, req WindowRequest) (EvalResult, error) {
	s.method, s.win = "swl", req
	return EvalResult{Allowed: true}, s.err
}

type ctxKey struct{}

func TestFallbackStore_ForwardsRequestsAndContext(t *testing.T) {
	ctx := context.WithValue(t.Context(), ctxKey{}, "req-1")
	tb := TokenBucketRequest{Key: "k", Rate: 5, Capacity: 20, Cost: 3, TTL: time.Hour}
	win := WindowRequest{Key: "k", Limit: 20, Window: time.Minute, Cost: 3, TTL: time.Hour}
	scaledTB, scaledWin := tb, win
	scaledTB.Rate, scaledTB.Capacity, scaledWin.Limit = 2.5, 10, 10

	for _, method := range []string{"tb", "fw", "swc", "swl"} {
		primary, secondary := &methodStore{err: errors.New("down")}, &methodStore{}
		var calls []string
		note := func(ctx context.Context, what string) {
			calls = append(calls, fmt.Sprintf("%s %v", what, ctx.Value(ctxKey{})))
		}
		fb := mustFallback(t, FallbackConfig{
			Primary: primary, Secondary: secondary, FallbackScaleFactor: 0.5,
			OnPrimaryError: func(ctx context.Context, _ error) { note(ctx, "error") },
			OnFallback:     func(ctx context.Context, key string, _ error) { note(ctx, "fallback "+key) },
		})

		var res EvalResult
		var err error
		switch method {
		case "tb":
			res, err = fb.AllowTokenBucket(ctx, tb)
		case "fw":
			res, err = fb.AllowFixedWindow(ctx, win)
		case "swc":
			res, err = fb.AllowSlidingWindowCounter(ctx, win)
		case "swl":
			res, err = fb.AllowSlidingWindowLog(ctx, win)
		}
		if err != nil || !res.Allowed || res.Limit != 10 {
			t.Errorf("%s: res=%+v err=%v, want allowed with the scaled limit 10", method, res, err)
		}
		if primary.method != method || secondary.method != method {
			t.Errorf("%s was sent to primary %q and secondary %q", method, primary.method, secondary.method)
		}
		if method == "tb" {
			if primary.tb != tb || secondary.tb != scaledTB {
				t.Errorf("tb: primary got %+v, secondary got %+v", primary.tb, secondary.tb)
			}
		} else if primary.win != win || secondary.win != scaledWin {
			t.Errorf("%s: primary got %+v, secondary got %+v", method, primary.win, secondary.win)
		}
		if want := []string{"error req-1", "fallback k req-1"}; !slices.Equal(calls, want) {
			t.Errorf("%s: callbacks %q, want %q", method, calls, want)
		}
		_ = fb.Close()
	}
}

type ttlRecordingStore struct {
	*Memory
	ttl time.Duration
}

func (s *ttlRecordingStore) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	s.ttl = req.TTL
	return s.Memory.AllowTokenBucket(ctx, req)
}

// Rate scales exactly but capacity is floored at 1, so a scaled bucket can refill more
// slowly than the original one and needs its TTL recalculated.
func TestFallbackStore_ScaledTokenBucketTTLCoversRefill(t *testing.T) {
	sec := &ttlRecordingStore{Memory: NewMemory()}
	fs := mustFallback(t, FallbackConfig{
		Primary:             &errStore{},
		Secondary:           sec,
		FallbackScaleFactor: 0.01,
	})
	defer func() { _ = fs.Close() }()

	// Original refill: 2/0.1 = 20s. Scaled refill: 1/0.001 = 1000s.
	if _, err := fs.AllowTokenBucket(context.Background(), TokenBucketRequest{Key: "k", Rate: 0.1, Capacity: 2, Cost: 1, TTL: 20 * time.Second}); err != nil {
		t.Fatalf("AllowTokenBucket: %v", err)
	}
	if sec.ttl < 1000*time.Second {
		t.Fatalf("secondary TTL = %v, want at least the 1000s refill time", sec.ttl)
	}
}

func TestFallbackStore_HalfOpenDuringProbe(t *testing.T) {
	var fb *FallbackStore
	var during CircuitState
	fail := true
	primary := &probeStore{Store: NewMemory(), reset: func() error {
		during = fb.BreakerState()
		if fail {
			return errors.New("down")
		}
		return nil
	}}
	fb = mustFallback(t, FallbackConfig{Primary: primary, Secondary: NewMemory(), FailureThreshold: 1, SuccessThreshold: 1, Cooldown: time.Millisecond})
	defer func() { _ = fb.Close() }()

	if err := fb.Reset(t.Context(), "k"); err == nil {
		t.Error("Reset hid the primary's error")
	}
	if got := fb.BreakerState(); during != CircuitClosed || got != CircuitOpen {
		t.Errorf("breaker went %v -> %v, want CLOSED -> OPEN", during, got)
	}
	fail = false
	time.Sleep(5 * time.Millisecond)
	if err := fb.Reset(t.Context(), "k"); err != nil {
		t.Errorf("Reset: %v", err)
	}
	if got := fb.BreakerState(); during != CircuitHalfOpen || got != CircuitClosed {
		t.Errorf("breaker went %v -> %v, want HALF_OPEN -> CLOSED", during, got)
	}
	if got := CircuitState(99).String(); got != "UNKNOWN" {
		t.Errorf("unknown state = %q", got)
	}
}

// probeStore runs reset and closeErr in place of the wrapped store's own Reset and Close.
type probeStore struct {
	Store
	reset    func() error
	closeErr error
}

func (s *probeStore) Reset(context.Context, string) error { return s.reset() }

func (s *probeStore) Close() error { return errors.Join(s.Store.Close(), s.closeErr) }

func TestFallbackStore_ReportsSecondaryErrors(t *testing.T) {
	down := errors.New("secondary down")
	secondary := &probeStore{Store: NewMemory(), reset: func() error { return down }, closeErr: down}
	fb := mustFallback(t, FallbackConfig{Primary: NewMemory(), Secondary: secondary})
	if err := fb.Reset(t.Context(), "k"); !errors.Is(err, down) {
		t.Errorf("Reset: %v, want %v", err, down)
	}
	if err := fb.Close(); !errors.Is(err, down) {
		t.Errorf("Close: %v, want %v", err, down)
	}
}

// A request the client has given up on must reach neither store.
func TestFallbackStore_CanceledRequestUsesNoQuota(t *testing.T) {
	fb := mustFallback(t, FallbackConfig{Primary: NewMemory(), Secondary: NewMemory()})
	defer func() { _ = fb.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, allow := range spend(ctx, fb, "k", 1, 1, 48*time.Hour) {
		if _, err := allow(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err=%v, want context.Canceled", name, err)
		}
	}
	if err := fb.Reset(ctx, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("Reset: %v, want context.Canceled", err)
	}
	for name, allow := range spend(t.Context(), fb, "k", 1, 1, 48*time.Hour) {
		if res, err := allow(); err != nil || !res.Allowed {
			t.Errorf("%s after the canceled request: res=%+v err=%v, want allowed", name, res, err)
		}
	}
}
