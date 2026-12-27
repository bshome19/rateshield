package rateshield

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

func TestOptions_Apply(t *testing.T) {
	mem := store.NewMemory()
	defer func() { _ = mem.Close() }()

	opts := defaultOptions()
	for _, opt := range []Option{
		WithAlgorithm(SlidingWindowCounterAlgorithm),
		WithRate(50),
		WithCapacity(100),
		WithLimit(500),
		WithWindow(5 * time.Minute),
		WithStore(mem),
		WithTTL(10 * time.Minute),
	} {
		opt(opts)
	}

	if opts.algorithm != SlidingWindowCounterAlgorithm {
		t.Errorf("expected SlidingWindowCounterAlgorithm, got %v", opts.algorithm)
	}
	if opts.rate != 50 {
		t.Errorf("expected rate 50, got %f", opts.rate)
	}
	if opts.capacity != 100 {
		t.Errorf("expected capacity 100, got %d", opts.capacity)
	}
	if opts.limit != 500 {
		t.Errorf("expected limit 500, got %d", opts.limit)
	}
	if opts.window != 5*time.Minute {
		t.Errorf("expected window 5m, got %v", opts.window)
	}
	if opts.store != mem {
		t.Errorf("store mismatch")
	}
	if opts.ttl != 10*time.Minute {
		t.Errorf("expected TTL 10m, got %v", opts.ttl)
	}
}

func TestNew_Algorithms(t *testing.T) {
	ctx := t.Context()

	// 1. Token Bucket
	tb, err := New(
		WithAlgorithm(TokenBucketAlgorithm),
		WithRate(10),
		WithCapacity(20),
	)
	if err != nil {
		t.Fatalf("failed to create TokenBucket: %v", err)
	}
	defer func() { _ = tb.Close() }()

	res, err := tb.Allow(ctx, "user1")
	if err != nil || !res.Allowed {
		t.Fatalf("TokenBucket Allow failed: %v", err)
	}

	// 2. Fixed Window
	fw, err := New(
		WithAlgorithm(FixedWindowAlgorithm),
		WithLimit(100),
		WithWindow(time.Minute),
	)
	if err != nil {
		t.Fatalf("failed to create FixedWindow: %v", err)
	}
	defer func() { _ = fw.Close() }()

	res, err = fw.Allow(ctx, "user1")
	if err != nil || !res.Allowed {
		t.Fatalf("FixedWindow Allow failed: %v", err)
	}

	// 3. Sliding Window Counter
	swc, err := New(
		WithAlgorithm(SlidingWindowCounterAlgorithm),
		WithLimit(100),
		WithWindow(time.Minute),
	)
	if err != nil {
		t.Fatalf("failed to create SlidingWindowCounter: %v", err)
	}
	defer func() { _ = swc.Close() }()

	res, err = swc.Allow(ctx, "user1")
	if err != nil || !res.Allowed {
		t.Fatalf("SlidingWindowCounter Allow failed: %v", err)
	}

	// 4. Sliding Window Log
	swl, err := New(
		WithAlgorithm(SlidingWindowLogAlgorithm),
		WithLimit(100),
		WithWindow(time.Minute),
	)
	if err != nil {
		t.Fatalf("failed to create SlidingWindow: %v", err)
	}
	defer func() { _ = swl.Close() }()

	res, err = swl.Allow(ctx, "user1")
	if err != nil || !res.Allowed {
		t.Fatalf("SlidingWindow Allow failed: %v", err)
	}
}

func TestNew_InvalidAlgorithm(t *testing.T) {
	_, err := New(WithAlgorithm(Algorithm(999)))
	if err == nil {
		t.Error("expected error for invalid algorithm")
	}
}

// Options that the selected algorithm does not use must be rejected, not ignored.
func TestNew_RejectsOptionsUnusedByAlgorithm(t *testing.T) {
	tests := []struct {
		name string
		opts []Option
	}{
		{"default algorithm with limit", []Option{WithLimit(100)}},
		{"default algorithm with window", []Option{WithWindow(time.Minute)}},
		{"token bucket with limit", []Option{WithLimit(100), WithAlgorithm(TokenBucketAlgorithm)}},
		{"fixed window with rate", []Option{WithAlgorithm(FixedWindowAlgorithm), WithRate(5)}},
		{"sliding counter with capacity", []Option{WithAlgorithm(SlidingWindowCounterAlgorithm), WithCapacity(5)}},
		{"sliding log with rate", []Option{WithAlgorithm(SlidingWindowLogAlgorithm), WithRate(5)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lim, err := New(tt.opts...)
			if err == nil {
				_ = lim.Close()
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

// A failed New must not leave the auto-created store's cleanup goroutine running.
func TestNew_InvalidConfigDoesNotLeakGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	for i := 0; i < 50; i++ {
		for _, opts := range [][]Option{
			{WithRate(-1)},
			{WithAlgorithm(Algorithm(999))},
			{WithAlgorithm(FixedWindowAlgorithm), WithLimit(-1)},
		} {
			if lim, err := New(opts...); err == nil || lim != nil {
				t.Fatalf("New = (%v, %v), want (nil, error)", lim, err)
			}
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+5 {
		t.Fatalf("goroutines grew from %d to %d after failed New calls", before, after)
	}
}

// A failed New must leave a caller-supplied store open and usable.
func TestNew_InvalidConfigKeepsCallerStoreOpen(t *testing.T) {
	st := &closeCountingStore{Memory: store.NewMemory()}
	defer func() { _ = st.Memory.Close() }()
	if _, err := New(WithStore(st), WithRate(-1)); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("err = %v, want ErrInvalidConfig", err)
	}
	if st.closes != 0 {
		t.Fatalf("caller-supplied store closed %d times", st.closes)
	}
}

// Named limiters sharing a store must keep separate quotas for the same key.
func TestWithName_IsolatesLimitersSharingStore(t *testing.T) {
	for _, alg := range []Algorithm{TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowLogAlgorithm, SlidingWindowCounterAlgorithm} {
		mem := store.NewMemory()
		defer func() { _ = mem.Close() }()
		build := func(name string, limit int64) Limiter {
			t.Helper()
			opts := []Option{WithName(name), WithAlgorithm(alg), WithStore(mem)}
			if alg == TokenBucketAlgorithm {
				opts = append(opts, WithRate(0.001), WithCapacity(limit))
			} else {
				opts = append(opts, WithLimit(limit), WithWindow(24*time.Hour))
			}
			lim, err := New(opts...)
			if err != nil {
				t.Fatalf("New(%s): %v", name, err)
			}
			return lim
		}
		api, login := build("api", 100), build("login", 5)

		if res, err := api.AllowN(t.Context(), "ip", 50); err != nil || !res.Allowed {
			t.Fatalf("alg %d api: res=%+v err=%v", alg, res, err)
		}
		if res, err := login.AllowN(t.Context(), "ip", 5); err != nil || !res.Allowed {
			t.Fatalf("alg %d: api traffic consumed login quota: res=%+v err=%v", alg, res, err)
		}
		if err := login.Reset(t.Context(), "ip"); err != nil {
			t.Fatalf("Reset: %v", err)
		}
		if res, err := login.AllowN(t.Context(), "ip", 5); err != nil || !res.Allowed {
			t.Fatalf("alg %d: Reset did not clear the named key: res=%+v err=%v", alg, res, err)
		}
		if res, err := api.Allow(t.Context(), "ip"); err != nil || res.Remaining > 49 {
			t.Fatalf("alg %d: resetting login also reset api: res=%+v err=%v", alg, res, err)
		}
	}
}

func TestWithName_HooksAndResolverSeeOriginalKey(t *testing.T) {
	var seen []string
	lim, err := New(
		WithName("api"),
		WithHooks(Hooks{OnAllow: func(_ context.Context, key string, _ Result) { seen = append(seen, key) }}),
		WithPolicyResolver(func(_ context.Context, key string) (Policy, bool) {
			seen = append(seen, key)
			return Policy{}, false
		}),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = lim.Close() }()
	if _, err := lim.Allow(t.Context(), "user"); err != nil {
		t.Fatalf("Allow: %v", err)
	}
	if len(seen) != 2 || seen[0] != "user" || seen[1] != "user" {
		t.Fatalf("callbacks saw %q, want the caller's key", seen)
	}
}

func TestWithName_RejectsAmbiguousNames(t *testing.T) {
	for _, name := range []string{"a:b", "{tag}", "with space", "é"} {
		if _, err := New(WithName(name)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("New(WithName(%q)) err = %v, want ErrInvalidConfig", name, err)
		}
	}
}

type closeCountingStore struct {
	*store.Memory
	closes int
}

func (s *closeCountingStore) Close() error {
	s.closes++
	return s.Memory.Close()
}
