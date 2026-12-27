package rateshield

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

func TestLimiters_RejectInvalidCostAndNegativeTTL(t *testing.T) {
	ctx := t.Context()

	limiters := make([]Limiter, 0, 4)
	tb, err := New(WithAlgorithm(TokenBucketAlgorithm), WithRate(10), WithCapacity(10))
	if err != nil {
		t.Fatalf("New TokenBucket: %v", err)
	}
	limiters = append(limiters, tb)

	fw, err := New(WithAlgorithm(FixedWindowAlgorithm), WithLimit(10), WithWindow(time.Minute))
	if err != nil {
		t.Fatalf("New FixedWindow: %v", err)
	}
	limiters = append(limiters, fw)

	swc, err := New(WithAlgorithm(SlidingWindowCounterAlgorithm), WithLimit(10), WithWindow(time.Minute))
	if err != nil {
		t.Fatalf("New SlidingWindowCounter: %v", err)
	}
	limiters = append(limiters, swc)

	swl, err := New(WithAlgorithm(SlidingWindowLogAlgorithm), WithLimit(10), WithWindow(time.Minute))
	if err != nil {
		t.Fatalf("New SlidingWindow: %v", err)
	}
	limiters = append(limiters, swl)

	for i, lim := range limiters {
		defer func(l Limiter) { _ = l.Close() }(lim)
		for _, badN := range []int64{0, -1, -50} {
			if _, err := lim.AllowN(ctx, "k1", badN); !errors.Is(err, ErrInvalidCost) {
				t.Errorf("limiter %d AllowN(%d) err = %v, want ErrInvalidCost", i, badN, err)
			}
		}
	}

	if _, err := New(WithAlgorithm(TokenBucketAlgorithm), WithRate(1), WithCapacity(1), WithTTL(-time.Second)); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("expected ErrInvalidConfig for negative TTL, got %v", err)
	}
}

func TestLimiters_HooksAndPolicyResolver(t *testing.T) {
	ctx := t.Context()

	var allows, denies, hookErrs int
	hooks := Hooks{
		OnAllow: func(context.Context, string, Result) { allows++ },
		OnDeny:  func(context.Context, string, Result) { denies++ },
		OnError: func(context.Context, string, error) { hookErrs++ },
	}

	resolver := func(_ context.Context, key string) (Policy, bool) {
		if key == "pro:tenant" {
			return Policy{Limit: 3, Window: time.Minute}, true
		}
		if key == "bad:tenant" {
			return Policy{Limit: -1, Window: time.Minute}, true
		}
		return Policy{}, false
	}

	fw, err := New(
		WithAlgorithm(FixedWindowAlgorithm),
		WithLimit(1),
		WithWindow(time.Minute),
		WithHooks(hooks),
		WithPolicyResolver(resolver),
	)
	if err != nil {
		t.Fatalf("New FixedWindow: %v", err)
	}
	defer func() { _ = fw.Close() }()

	// Free tier uses default limit=1
	res, err := fw.Allow(ctx, "free:tenant")
	if err != nil || !res.Allowed || res.Limit != 1 {
		t.Fatalf("free tier first req: res=%+v err=%v", res, err)
	}
	res, err = fw.Allow(ctx, "free:tenant")
	if err != nil || res.Allowed {
		t.Fatalf("free tier second req should deny: res=%+v err=%v", res, err)
	}

	// Pro tier gets dynamic limit=3
	for i := 0; i < 3; i++ {
		res, err = fw.Allow(ctx, "pro:tenant")
		if err != nil || !res.Allowed || res.Limit != 3 {
			t.Fatalf("pro tier req %d: res=%+v err=%v", i+1, res, err)
		}
	}
	res, err = fw.Allow(ctx, "pro:tenant")
	if err != nil || res.Allowed {
		t.Fatalf("pro tier 4th req should deny: res=%+v err=%v", res, err)
	}

	// Invalid dynamic policy falls back to the default limit=1 and is reported
	if res, err := fw.Allow(ctx, "bad:tenant"); err != nil || !res.Allowed || res.Limit != 1 {
		t.Fatalf("bad policy: res=%+v err=%v, want the default limit", res, err)
	}

	if allows != 5 || denies != 2 || hookErrs != 1 {
		t.Fatalf("unexpected hook counts: allows=%d denies=%d errs=%d", allows, denies, hookErrs)
	}

	// TokenBucket dynamic policy
	tb, err := New(
		WithAlgorithm(TokenBucketAlgorithm),
		WithRate(1),
		WithCapacity(1),
		WithPolicyResolver(func(_ context.Context, key string) (Policy, bool) {
			if key == "burst" {
				return Policy{Rate: 10, Capacity: 5}, true
			}
			return Policy{}, false
		}),
	)
	if err != nil {
		t.Fatalf("New TokenBucket: %v", err)
	}
	defer func() { _ = tb.Close() }()

	tbRes, err := tb.Allow(ctx, "burst")
	if err != nil || !tbRes.Allowed || tbRes.Limit != 5 {
		t.Fatalf("unexpected TB dynamic policy result: res=%+v err=%v", tbRes, err)
	}
}

type failingPrimaryStore struct {
	err error
}

func (f *failingPrimaryStore) Reset(ctx context.Context, key string) error { return f.err }

func (f *failingPrimaryStore) AllowTokenBucket(ctx context.Context, req store.TokenBucketRequest) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}

func (f *failingPrimaryStore) AllowFixedWindow(ctx context.Context, req store.WindowRequest) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}

func (f *failingPrimaryStore) AllowSlidingWindowCounter(ctx context.Context, req store.WindowRequest) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}

func (f *failingPrimaryStore) AllowSlidingWindowLog(ctx context.Context, req store.WindowRequest) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}

func (f *failingPrimaryStore) Close() error { return nil }

func TestLimiters_PropagateScaledFallbackLimit(t *testing.T) {
	ctx := t.Context()
	secondary := store.NewMemory()
	defer func() { _ = secondary.Close() }()

	fb, err := store.NewFallback(store.FallbackConfig{
		Primary:             &failingPrimaryStore{err: errors.New("primary down")},
		Secondary:           secondary,
		FallbackScaleFactor: 0.25, // 20 * 0.25 = 5
	})
	if err != nil {
		t.Fatalf("NewFallback: %v", err)
	}
	defer func() { _ = fb.Close() }()

	fw, err := New(
		WithAlgorithm(FixedWindowAlgorithm),
		WithLimit(20),
		WithWindow(time.Minute),
		WithStore(fb),
	)
	if err != nil {
		t.Fatalf("New FixedWindow: %v", err)
	}
	res, err := fw.Allow(ctx, "tenant")
	if err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if res.Limit != 5 {
		t.Fatalf("expected Result.Limit to match scaled fallback limit 5, got %d", res.Limit)
	}
}

func TestLimiters_RejectNaNInfRateAndWindowOverflow(t *testing.T) {
	ctx := t.Context()
	mem := store.NewMemory()
	defer func() { _ = mem.Close() }()

	// Reject NaN / +Inf / -Inf rates in constructors.
	for _, badRate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, -1} {
		if _, err := NewTokenBucket(TokenBucketConfig{
			Rate:     badRate,
			Capacity: 5,
			Store:    mem,
		}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("NewTokenBucket(rate=%v) err=%v, want ErrInvalidConfig", badRate, err)
		}
	}

	// NaN / Inf rates returned by PolicyResolver must not lift the configured limit.
	tb, err := NewTokenBucket(TokenBucketConfig{
		Rate:     10,
		Capacity: 5,
		Store:    mem,
		PolicyResolver: func(_ context.Context, key string) (Policy, bool) {
			if key == "nan" {
				return Policy{Rate: math.NaN(), Capacity: 5}, true
			}
			if key == "inf" {
				return Policy{Rate: math.Inf(1), Capacity: 5}, true
			}
			return Policy{}, false
		},
	})
	if err != nil {
		t.Fatalf("NewTokenBucket: %v", err)
	}
	for _, key := range []string{"nan", "inf"} {
		if res, err := tb.AllowN(ctx, key, 6); err != nil || res.Allowed || res.Limit != 5 {
			t.Errorf("%s policy rate: res=%+v err=%v, want cost 6 denied by capacity 5", key, res, err)
		}
	}

	// Window * 2 overflow guard across all window limiters.
	hugeWindow := time.Duration(math.MaxInt64/2 + 1)
	fw, err := NewFixedWindow(FixedWindowConfig{Limit: 5, Window: hugeWindow, Store: mem})
	if err != nil || fw.ttl != math.MaxInt64 {
		t.Fatalf("FixedWindow huge window: ttl=%v err=%v", fw.ttl, err)
	}
	swc, err := NewSlidingWindowCounter(SlidingWindowCounterConfig{Limit: 5, Window: hugeWindow, Store: mem})
	if err != nil || swc.ttl != math.MaxInt64 {
		t.Fatalf("SlidingWindowCounter huge window: ttl=%v err=%v", swc.ttl, err)
	}
	sw, err := NewSlidingWindowLog(SlidingWindowLogConfig{Limit: 5, Window: hugeWindow, Store: mem})
	if err != nil || sw.ttl != math.MaxInt64 {
		t.Fatalf("SlidingWindow huge window: ttl=%v err=%v", sw.ttl, err)
	}

	// Dynamic PolicyResolver expanding Window with p.TTL == 0 must raise ttl >= resolved window.
	dynSW, err := NewSlidingWindowLog(SlidingWindowLogConfig{
		Limit:  2,
		Window: 10 * time.Millisecond,
		TTL:    20 * time.Millisecond,
		Store:  mem,
		PolicyResolver: func(_ context.Context, key string) (Policy, bool) {
			if key == "long" {
				return Policy{Limit: 1, Window: 200 * time.Millisecond}, true
			}
			return Policy{}, false
		},
	})
	if err != nil {
		t.Fatalf("NewSlidingWindowLog dynamic: %v", err)
	}
	if res, err := dynSW.Allow(ctx, "long"); err != nil || !res.Allowed {
		t.Fatalf("first long window req: res=%+v err=%v", res, err)
	}
	time.Sleep(40 * time.Millisecond) // > default 20ms TTL, < dynamic 200ms window
	if res, err := dynSW.Allow(ctx, "long"); err != nil || res.Allowed {
		t.Fatalf("expected dynamic long-window entry to survive past default TTL, got res=%+v err=%v", res, err)
	}
}

type ctxKey struct{}

// Hooks and policy resolvers need the request's context for tracing and cancellation.
func TestCallbacks_ReceiveRequestContext(t *testing.T) {
	ctx := context.WithValue(t.Context(), ctxKey{}, "trace-1")
	for _, alg := range allAlgorithms {
		var calls []string
		note := func(ctx context.Context, what, key string) {
			calls = append(calls, fmt.Sprintf("%s %s %v", what, key, ctx.Value(ctxKey{})))
		}
		hooks := Hooks{
			OnAllow: func(ctx context.Context, key string, _ Result) { note(ctx, "allow", key) },
			OnDeny:  func(ctx context.Context, key string, _ Result) { note(ctx, "deny", key) },
			OnError: func(ctx context.Context, key string, _ error) { note(ctx, "error", key) },
		}
		resolver := func(ctx context.Context, key string) (Policy, bool) {
			note(ctx, "policy", key)
			return Policy{}, key == "bad"
		}
		lim, err := New(append(quota(alg, 1), WithHooks(hooks), WithPolicyResolver(resolver))...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		for _, key := range []string{"k", "k", "bad"} {
			if _, err := lim.Allow(ctx, key); err != nil {
				t.Fatalf("Allow: %v", err)
			}
		}
		_ = lim.Close()

		down, err := New(append(quota(alg, 1), WithHooks(hooks), WithStore(&failingPrimaryStore{err: errors.New("down")}))...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if res, err := down.Allow(ctx, "down"); err == nil || res != (Result{}) {
			t.Errorf("failing store: res=%+v err=%v, want an error and a zero Result", res, err)
		}

		want := []string{
			"policy k trace-1", "allow k trace-1",
			"policy k trace-1", "deny k trace-1",
			"policy bad trace-1", "error bad trace-1", "allow bad trace-1",
			"error down trace-1",
		}
		if !slices.Equal(calls, want) {
			t.Errorf("algorithm %d: calls = %q, want %q", alg, calls, want)
		}
	}
}

func TestErrInvalidCost_IsTheStoreError(t *testing.T) {
	if !errors.Is(ErrInvalidCost, store.ErrInvalidCost) {
		t.Error("store.ErrInvalidCost and ErrInvalidCost should be the same error")
	}
}

// Allow replaced AllowFast, so it must not allocate either, even through the interface.
func TestAllow_DoesNotAllocate(t *testing.T) {
	for _, alg := range []Algorithm{TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowCounterAlgorithm} {
		lim, err := New(quota(alg, 1000)...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		ctx := t.Context()
		allocs := testing.AllocsPerRun(200, func() {
			if _, err := lim.Allow(ctx, "k"); err != nil {
				t.Fatal(err)
			}
		})
		_ = lim.Close()
		if allocs != 0 {
			t.Errorf("algorithm %d: Allow makes %v allocations, want 0", alg, allocs)
		}
	}
}

var allAlgorithms = []Algorithm{
	TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowLogAlgorithm, SlidingWindowCounterAlgorithm,
}

// quota returns options granting limit requests that do not refill during a test.
func quota(alg Algorithm, limit int64) []Option {
	if alg == TokenBucketAlgorithm {
		return []Option{WithAlgorithm(alg), WithRate(0.0001), WithCapacity(limit)}
	}
	return []Option{WithAlgorithm(alg), WithLimit(limit), WithWindow(24 * time.Hour)}
}

// An unusable policy must neither lift the limit nor fail the request.
func TestPolicyResolver_InvalidPolicyKeepsConfiguredLimit(t *testing.T) {
	policies := map[string]Policy{
		"zero value":   {},
		"zero limit":   {Rate: 0, Capacity: 0, Limit: 0, Window: time.Hour},
		"negative ttl": {Rate: 1, Capacity: 100, Limit: 100, Window: time.Hour, TTL: -1},
	}
	for _, alg := range allAlgorithms {
		for name, policy := range policies {
			t.Run(name, func(t *testing.T) {
				var hookErrs []error
				lim, err := New(append(quota(alg, 2),
					WithPolicyResolver(func(context.Context, string) (Policy, bool) { return policy, true }),
					WithHooks(Hooks{OnError: func(_ context.Context, key string, err error) {
						if key != "tenant" {
							t.Errorf("OnError key = %q, want tenant", key)
						}
						hookErrs = append(hookErrs, err)
					}}),
				)...)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				defer func() { _ = lim.Close() }()

				for i, want := range []bool{true, true, false} {
					res, err := lim.Allow(t.Context(), "tenant")
					if err != nil || res.Allowed != want || res.Limit != 2 {
						t.Fatalf("algorithm %d request %d: res=%+v err=%v, want allowed=%v with limit 2", alg, i+1, res, err, want)
					}
				}
				if len(hookErrs) != 3 {
					t.Fatalf("OnError called %d times, want 3", len(hookErrs))
				}
				if !errors.Is(hookErrs[0], ErrInvalidConfig) {
					t.Errorf("OnError err = %v, want ErrInvalidConfig", hookErrs[0])
				}
			})
		}
	}
}

// Closing one limiter must not break others that share its store.
func TestLimiterClose_LeavesCallerStoreOpen(t *testing.T) {
	for _, alg := range allAlgorithms {
		st := &closeCountingStore{Memory: store.NewMemory()}
		lim, err := New(append(quota(alg, 1), WithStore(st))...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := lim.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if st.closes != 0 {
			t.Errorf("algorithm %d: Close closed the caller's store", alg)
		}
		_ = st.Memory.Close()
	}
}

// The store New creates has a cleanup goroutine that Close must stop.
func TestLimiterClose_ClosesStoreCreatedByNew(t *testing.T) {
	const perAlgorithm = 25
	before := runtime.NumGoroutine()
	for _, alg := range allAlgorithms {
		for range perAlgorithm {
			lim, err := New(quota(alg, 1)...)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			for range 2 { // Close is idempotent
				if err := lim.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
			}
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+5 {
		t.Errorf("goroutines grew from %d to %d: Close left stores running", before, after)
	}
}

func TestReset_RejectsEmptyKey(t *testing.T) {
	for _, alg := range allAlgorithms {
		lim, err := New(quota(alg, 1)...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := lim.Reset(t.Context(), ""); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("algorithm %d: Reset(\"\") = %v, want ErrInvalidKey", alg, err)
		}
		_ = lim.Close()
	}
}

type ttlStore struct {
	store.Store
	ttl time.Duration
}

func (s *ttlStore) AllowFixedWindow(_ context.Context, req store.WindowRequest) (store.EvalResult, error) {
	s.ttl = req.TTL
	return store.EvalResult{Allowed: true}, nil
}

func TestPolicyResolver_TTL(t *testing.T) {
	for _, tt := range []struct {
		name   string
		policy Policy
		want   time.Duration
	}{
		{"policy TTL is used", Policy{Limit: 1, Window: time.Minute, TTL: 5 * time.Hour}, 5 * time.Hour},
		{"limiter TTL is kept when long enough", Policy{Limit: 1, Window: time.Minute}, time.Hour},
		{"limiter TTL is raised for a longer window", Policy{Limit: 1, Window: 24 * time.Hour}, 48 * time.Hour},
	} {
		s := &ttlStore{}
		lim, err := NewFixedWindow(FixedWindowConfig{
			Limit: 1, Window: time.Minute, TTL: time.Hour, Store: s,
			PolicyResolver: func(context.Context, string) (Policy, bool) { return tt.policy, true },
		})
		if err != nil {
			t.Fatalf("NewFixedWindow: %v", err)
		}
		if _, err := lim.Allow(t.Context(), "k"); err != nil || s.ttl != tt.want {
			t.Errorf("%s: ttl=%v err=%v, want %v", tt.name, s.ttl, err, tt.want)
		}
	}
}
