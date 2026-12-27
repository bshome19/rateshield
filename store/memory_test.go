package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func TestNewMemory(t *testing.T) {
	m := NewMemory()
	if m == nil {
		t.Fatal("NewMemory returned nil")
	}
	defer func() { _ = m.Close() }()

	if m.shards[0] == nil {
		t.Error("shards not initialized")
	}
	if m.closeCh == nil {
		t.Error("closeCh not initialized")
	}
}

// spend uses n from a quota of limit per day with every algorithm in turn.
func spend(ctx context.Context, s Store, key string, limit, n int64, ttl time.Duration) map[string]func() (EvalResult, error) {
	tb := TokenBucketRequest{Key: key, Rate: float64(limit) / 86400, Capacity: limit, Cost: n, TTL: ttl}
	win := WindowRequest{Key: key, Limit: limit, Window: 24 * time.Hour, Cost: n, TTL: ttl}
	return map[string]func() (EvalResult, error){
		"token bucket":           func() (EvalResult, error) { return s.AllowTokenBucket(ctx, tb) },
		"fixed window":           func() (EvalResult, error) { return s.AllowFixedWindow(ctx, win) },
		"sliding window counter": func() (EvalResult, error) { return s.AllowSlidingWindowCounter(ctx, win) },
		"sliding window log":     func() (EvalResult, error) { return s.AllowSlidingWindowLog(ctx, win) },
	}
}

func TestMemory_Reset(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()
	ctx := t.Context()

	if err := m.Reset(ctx, "never-used"); err != nil {
		t.Errorf("Reset of an unknown key: %v", err)
	}
	for name, allow := range spend(ctx, m, "k", 1, 1, 48*time.Hour) {
		for i, want := range []bool{true, false} {
			if res, err := allow(); err != nil || res.Allowed != want {
				t.Fatalf("%s request %d: res=%+v err=%v, want allowed=%v", name, i+1, res, err, want)
			}
		}
		if err := m.Reset(ctx, "k"); err != nil {
			t.Fatalf("Reset: %v", err)
		}
		if res, err := allow(); err != nil || !res.Allowed {
			t.Errorf("%s after Reset: res=%+v err=%v, want allowed", name, res, err)
		}
	}
}

func TestMemory_TTL(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()
	ctx := t.Context()
	take := func(key string, capacity int64) EvalResult {
		t.Helper()
		res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: key, Rate: 1e-6, Capacity: capacity, Cost: 1, TTL: 200 * time.Millisecond})
		if err != nil {
			t.Fatalf("AllowTokenBucket: %v", err)
		}
		return res
	}

	// State is forgotten once the TTL has passed.
	take("expires", 1)
	if take("expires", 1).Allowed {
		t.Error("bucket was forgotten before its TTL")
	}
	// Each allowed request restarts the TTL.
	take("refreshed", 5)
	time.Sleep(120 * time.Millisecond)
	take("refreshed", 5)
	time.Sleep(120 * time.Millisecond)
	if res := take("refreshed", 5); res.Remaining != 2 {
		t.Errorf("refreshed bucket has %d left, want 2", res.Remaining)
	}
	if !take("expires", 1).Allowed {
		t.Error("bucket outlived its TTL")
	}
}

func TestMemory_ConcurrentRequestsNeverExceedLimit(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	for _, key := range []string{"a", "b"} {
		for name, allow := range spend(t.Context(), m, key, 50, 1, 48*time.Hour) {
			var allowed atomic.Int64
			var wg sync.WaitGroup
			for range 200 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if res, err := allow(); err == nil && res.Allowed {
						allowed.Add(1)
					}
				}()
			}
			wg.Wait()
			if got := allowed.Load(); got != 50 {
				t.Errorf("%s on %q allowed %d, want 50", name, key, got)
			}
		}
	}
}

// With named fields it is easy to forget Cost. That must be an error, not a free request.
func TestStores_RejectCostBelowOne(t *testing.T) {
	m := NewMemory()
	primaryErrs := 0
	fb := mustFallback(t, FallbackConfig{
		Primary: NewMemory(), Secondary: NewMemory(), FailureThreshold: 1,
		OnPrimaryError: func(context.Context, error) { primaryErrs++ },
	})
	defer func() { _, _ = m.Close(), fb.Close() }()

	for _, s := range []Store{m, fb} {
		for _, cost := range []int64{0, -1} {
			for name, allow := range spend(t.Context(), s, "k", 10, cost, time.Hour) {
				if res, err := allow(); !errors.Is(err, ErrInvalidCost) || res.Allowed {
					t.Errorf("%T %s cost %d: res=%+v err=%v, want ErrInvalidCost", s, name, cost, res, err)
				}
			}
		}
	}
	if primaryErrs != 0 {
		t.Errorf("an invalid cost was counted as %d primary store failures", primaryErrs)
	}
}

func TestMemory_Close(t *testing.T) {
	m := NewMemory()

	err := m.Close()
	if err != nil {
		t.Errorf("Close failed: %v", err)
	}

	// Idempotent close - calling again must not panic
	err = m.Close()
	if err != nil {
		t.Errorf("Repeated Close failed: %v", err)
	}
}

func TestMemory_AtomicAlgorithms(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	now := time.Now()

	// Token Bucket
	tbRes, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "tb_key", Rate: 10.0, Capacity: 5, Cost: 1, TTL: time.Minute})
	if err != nil || !tbRes.Allowed {
		t.Errorf("Memory AllowTokenBucket failed: %v", err)
	}

	// Fixed Window
	fwRes, err := m.AllowFixedWindow(ctx, WindowRequest{Key: "fw_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil || !fwRes.Allowed {
		t.Errorf("Memory AllowFixedWindow failed: %v", err)
	}

	// Sliding Window Counter
	swcRes, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "swc_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil || !swcRes.Allowed {
		t.Errorf("Memory AllowSlidingWindowCounter failed: %v", err)
	}

	// Sliding Window Log
	swlRes, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil || !swlRes.Allowed {
		t.Errorf("Memory AllowSlidingWindowLog failed: %v", err)
	}

	// Edge case: n > limit
	fwExceed, _ := m.AllowFixedWindow(ctx, WindowRequest{Key: "fw_exceed", Limit: 2, Window: time.Minute, Cost: 5, TTL: time.Minute})
	if fwExceed.Allowed {
		t.Error("Expected fwExceed to be denied")
	}

	swcExceed, _ := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "swc_exceed", Limit: 2, Window: time.Minute, Cost: 5, TTL: time.Minute})
	if swcExceed.Allowed {
		t.Error("Expected swcExceed to be denied")
	}

	swlExceed, _ := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_exceed", Limit: 2, Window: time.Minute, Cost: 5, TTL: time.Minute})
	if swlExceed.Allowed {
		t.Error("Expected swlExceed to be denied")
	}
	_ = now
}

func TestMemory_BoundedMaxEntries(t *testing.T) {
	m := NewMemoryWithConfig(MemoryConfig{
		CleanupInterval: time.Minute,
		MaxEntries:      128, // 2 entries per shard across 64 shards
	})
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	for i := 0; i < 500; i++ {
		key := fmt.Sprintf("flood-ip-%d", i)
		if _, err := m.AllowFixedWindow(ctx, WindowRequest{Key: key, Limit: 10, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil {
			t.Fatalf("AllowFixedWindow failed: %v", err)
		}
	}

	totalStored := 0
	for _, s := range m.shards {
		s.mu.Lock()
		totalStored += len(s.data)
		s.mu.Unlock()
	}
	if totalStored > 128 {
		t.Fatalf("expected bounded entries <= 128, got %d", totalStored)
	}
}

func TestMemory_ShardCacheLinePadding(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-byte cache-line padding check applies to 64-bit architectures")
	}
	if got := unsafe.Sizeof(shard{}); got != 64 {
		t.Fatalf("expected shard size to equal 64 bytes (single cache line), got %d", got)
	}
}

func TestMemory_HardeningRegressions(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	// Canceled context rejected by every method.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, allow := range spend(canceled, m, "k", 1, 1, time.Minute) {
		if _, err := allow(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s canceled err = %v, want context.Canceled", name, err)
		}
	}
	if err := m.Reset(canceled, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("Reset canceled err = %v, want context.Canceled", err)
	}

	// Tiny positive rate and NaN/Inf rates must not overflow duration or poison tokens.
	ctx := t.Context()
	if res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "tiny", Rate: 1e-20, Capacity: 1, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("tiny rate seed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "tiny", Rate: 1e-20, Capacity: 1, Cost: 1, TTL: time.Minute}); err != nil || res.Allowed || res.RetryAfter != time.Duration(math.MaxInt64) {
		t.Fatalf("tiny rate denied should clamp RetryAfter to MaxInt64, got res=%+v err=%v", res, err)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "badrate", Rate: bad, Capacity: 2, Cost: 1, TTL: time.Second})
		if err != nil || res.Remaining < 0 || res.RetryAfter < 0 {
			t.Fatalf("bad rate %v caused invalid result: res=%+v err=%v", bad, res, err)
		}
		sh := m.getShard("badrate")
		sh.mu.Lock()
		tok := sh.data[entryKey{"badrate", kindTokenBucket}].tokens
		sh.mu.Unlock()
		if math.IsNaN(tok) || math.IsInf(tok, 0) {
			t.Fatalf("bad rate %v poisoned stored tokens: %v", bad, tok)
		}
	}

	// SlidingWindowLog enforces window floor on expiresAt and clears evicted slice tails.
	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_floor", Limit: 1, Window: 100 * time.Millisecond, Cost: 1, TTL: time.Millisecond}); err != nil || !res.Allowed {
		t.Fatalf("swl_floor first: res=%+v err=%v", res, err)
	}
	time.Sleep(20 * time.Millisecond) // > ttl(1ms), < window(100ms)
	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_floor", Limit: 1, Window: 100 * time.Millisecond, Cost: 1, TTL: time.Millisecond}); err != nil || res.Allowed {
		t.Fatalf("expected swl_floor entry to stay active for window duration, got res=%+v err=%v", res, err)
	}
	// Trigger binary search eviction and confirm tail entries are cleared.
	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_clear", Limit: 3, Window: 25 * time.Millisecond, Cost: 2, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("swl_clear seed: res=%+v err=%v", res, err)
	}
	time.Sleep(35 * time.Millisecond)
	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_clear", Limit: 3, Window: 25 * time.Millisecond, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("swl_clear post-expiry: res=%+v err=%v", res, err)
	}
	sh := m.getShard("swl_clear")
	sh.mu.Lock()
	entry := sh.data[entryKey{"swl_clear", kindSlidingLog}]
	fullSlice := entry.requests[:cap(entry.requests)]
	for i := len(entry.requests); i < len(fullSlice); i++ {
		if !fullSlice[i].IsZero() {
			sh.mu.Unlock()
			t.Fatalf("expected evicted tail slot %d to be zeroed by clear()", i)
		}
	}
	sh.mu.Unlock()

	// SlidingWindowLog with window <= 0 clamps safely to 1ms.
	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_zero_win", Limit: 1, Window: 0, Cost: 1, TTL: time.Second}); err != nil || !res.Allowed {
		t.Fatalf("swl_zero_win: res=%+v err=%v", res, err)
	}

	// TokenBucket denied on arrival does not retain an entry, and denied without refill does not extend TTL.
	if res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "tb_denied_new", Rate: 1, Capacity: 1, Cost: 5, TTL: time.Minute}); err != nil || res.Allowed {
		t.Fatalf("tb_denied_new: res=%+v err=%v", res, err)
	}
	newSh := m.getShard("tb_denied_new")
	newSh.mu.Lock()
	_, exists := newSh.data[entryKey{"tb_denied_new", kindTokenBucket}]
	newSh.mu.Unlock()
	if exists {
		t.Fatalf("expected brand-new denied TokenBucket key not to be retained")
	}

	if res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "tb_no_extend", Rate: 1, Capacity: 1, Cost: 1, TTL: 30 * time.Second}); err != nil || !res.Allowed {
		t.Fatalf("tb_no_extend seed: res=%+v err=%v", res, err)
	}
	extSh := m.getShard("tb_no_extend")
	extSh.mu.Lock()
	origExpiry := extSh.data[entryKey{"tb_no_extend", kindTokenBucket}].expiresAt
	extSh.mu.Unlock()
	if res, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: "tb_no_extend", Rate: 1, Capacity: 1, Cost: 1, TTL: 10 * time.Minute}); err != nil || res.Allowed {
		t.Fatalf("tb_no_extend denied: res=%+v err=%v", res, err)
	}
	extSh.mu.Lock()
	afterExpiry := extSh.data[entryKey{"tb_no_extend", kindTokenBucket}].expiresAt
	extSh.mu.Unlock()
	if afterExpiry.After(origExpiry) {
		t.Fatalf("denied TokenBucket request extended expiresAt from %v to %v", origExpiry, afterExpiry)
	}
}

func TestMemory_Int64OverflowProtection(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	// Seed count = 1, then request math.MaxInt64: must NOT overflow int64 to negative and allow.
	if res, err := m.AllowFixedWindow(ctx, WindowRequest{Key: "fw_ovf", Limit: 10, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("seed AllowFixedWindow failed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowFixedWindow(ctx, WindowRequest{Key: "fw_ovf", Limit: 10, Window: time.Minute, Cost: math.MaxInt64, TTL: time.Minute}); err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost to be denied in fixed window, got res=%+v err=%v", res, err)
	}

	if res, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "swc_ovf", Limit: 10, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("seed AllowSlidingWindowCounter failed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "swc_ovf", Limit: 10, Window: time.Minute, Cost: math.MaxInt64, TTL: time.Minute}); err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost to be denied in sliding window counter, got res=%+v err=%v", res, err)
	}

	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_ovf", Limit: 10, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("seed AllowSlidingWindowLog failed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: "swl_ovf", Limit: 10, Window: time.Minute, Cost: math.MaxInt64, TTL: time.Minute}); err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost to be denied in sliding window log, got res=%+v err=%v", res, err)
	}
}

func FuzzMemoryStore(f *testing.F) {
	f.Add("user:1", int64(1), int64(5), int64(1000), int64(2000))
	f.Add("", int64(0), int64(0), int64(0), int64(-10))
	f.Add("hot-key", int64(math.MaxInt64), int64(10), int64(-500), int64(500))
	f.Add("tenant:{42}", int64(2), int64(1), int64(0), int64(0))

	m := NewMemoryWithConfig(MemoryConfig{
		CleanupInterval: time.Minute,
		MaxEntries:      64,
	})
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	f.Fuzz(func(t *testing.T, key string, n, limit, windowMs, ttlMs int64) {
		if n <= 0 || limit <= 0 {
			return
		}
		if windowMs > 86400_000 {
			windowMs = 86400_000
		}
		if ttlMs > 86400_000 {
			ttlMs = 86400_000
		}
		window := time.Duration(windowMs) * time.Millisecond
		ttl := time.Duration(ttlMs) * time.Millisecond

		tbRes, err := m.AllowTokenBucket(ctx, TokenBucketRequest{Key: key, Rate: 10, Capacity: limit, Cost: n, TTL: ttl})
		if err != nil {
			t.Fatalf("AllowTokenBucket err: %v", err)
		}
		if tbRes.Remaining < 0 || tbRes.RetryAfter < 0 {
			t.Fatalf("invalid TB result: %+v", tbRes)
		}

		fwRes, err := m.AllowFixedWindow(ctx, WindowRequest{Key: key, Limit: limit, Window: window, Cost: n, TTL: ttl})
		if err != nil {
			t.Fatalf("AllowFixedWindow err: %v", err)
		}
		if fwRes.Remaining < 0 || fwRes.RetryAfter < 0 {
			t.Fatalf("invalid FW result: %+v", fwRes)
		}

		swcRes, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: key, Limit: limit, Window: window, Cost: n, TTL: ttl})
		if err != nil {
			t.Fatalf("AllowSlidingWindowCounter err: %v", err)
		}
		if swcRes.Remaining < 0 || swcRes.RetryAfter < 0 {
			t.Fatalf("invalid SWC result: %+v", swcRes)
		}

		if n <= 1000 {
			swlRes, err := m.AllowSlidingWindowLog(ctx, WindowRequest{Key: key, Limit: limit, Window: window, Cost: n, TTL: ttl})
			if err != nil {
				t.Fatalf("AllowSlidingWindowLog err: %v", err)
			}
			if swlRes.Remaining < 0 || swlRes.RetryAfter < 0 {
				t.Fatalf("invalid SWL result: %+v", swlRes)
			}
		}
	})
}

type evalFunc func(m *Memory, key string, n int64) (EvalResult, error)

func memoryAlgorithms() map[string]evalFunc {
	const limit = 5
	return map[string]evalFunc{
		"token_bucket": func(m *Memory, key string, n int64) (EvalResult, error) {
			return m.AllowTokenBucket(context.Background(), TokenBucketRequest{Key: key, Rate: 0.001, Capacity: limit, Cost: n, TTL: time.Hour})
		},
		"fixed_window": func(m *Memory, key string, n int64) (EvalResult, error) {
			return m.AllowFixedWindow(context.Background(), WindowRequest{Key: key, Limit: limit, Window: 24 * time.Hour, Cost: n, TTL: time.Hour})
		},
		"sliding_counter": func(m *Memory, key string, n int64) (EvalResult, error) {
			return m.AllowSlidingWindowCounter(context.Background(), WindowRequest{Key: key, Limit: limit, Window: 24 * time.Hour, Cost: n, TTL: time.Hour})
		},
		"sliding_log": func(m *Memory, key string, n int64) (EvalResult, error) {
			return m.AllowSlidingWindowLog(context.Background(), WindowRequest{Key: key, Limit: limit, Window: 24 * time.Hour, Cost: n, TTL: time.Hour})
		},
	}
}

// Different algorithms evaluating the same key must not corrupt each other, as with Redis.
func TestMemory_AlgorithmsDoNotShareState(t *testing.T) {
	algs := memoryAlgorithms()
	for first, runFirst := range algs {
		for second, runSecond := range algs {
			if first == second {
				continue
			}
			t.Run(first+"_then_"+second, func(t *testing.T) {
				m := NewMemory()
				defer func() { _ = m.Close() }()
				if res, err := runFirst(m, "k", 5); err != nil || !res.Allowed {
					t.Fatalf("first: res=%+v err=%v", res, err)
				}
				if res, err := runSecond(m, "k", 5); err != nil || !res.Allowed || res.Remaining != 0 {
					t.Fatalf("second: res=%+v err=%v, want its own full quota", res, err)
				}
				if res, err := runFirst(m, "k", 1); err != nil || res.Allowed {
					t.Fatalf("first lost its state: res=%+v err=%v", res, err)
				}
			})
		}
	}
}

func TestMemory_ResetClearsEveryAlgorithm(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()
	algs := memoryAlgorithms()
	for name, run := range algs {
		if res, err := run(m, "k", 5); err != nil || !res.Allowed {
			t.Fatalf("%s drain: res=%+v err=%v", name, res, err)
		}
	}
	if err := m.Reset(context.Background(), "k"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	for name, run := range algs {
		if res, err := run(m, "k", 5); err != nil || !res.Allowed {
			t.Errorf("%s after Reset: res=%+v err=%v", name, res, err)
		}
	}
}

// Waiting exactly RetryAfter must be enough for the same request to succeed.
func TestMemory_SlidingWindowCounterRetryAfterIsSufficient(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()
	const window = 200 * time.Millisecond
	ctx := context.Background()

	// Start just after a boundary so the drain and the denial land in one window.
	time.Sleep(time.Until(time.Now().Truncate(window).Add(window + 5*time.Millisecond)))
	if res, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "k", Limit: 10, Window: window, Cost: 10}); err != nil || !res.Allowed {
		t.Fatalf("drain: res=%+v err=%v", res, err)
	}
	res, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "k", Limit: 10, Window: window, Cost: 5})
	if err != nil || res.Allowed {
		t.Fatalf("expected denial: res=%+v err=%v", res, err)
	}
	time.Sleep(res.RetryAfter)
	if again, err := m.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "k", Limit: 10, Window: window, Cost: 5}); err != nil || !again.Allowed {
		t.Fatalf("denied again after waiting RetryAfter=%v: res=%+v err=%v", res.RetryAfter, again, err)
	}
}

// Checks the closed-form wait against a millisecond-by-millisecond search.
func TestSlidingCounterRetryMs_MatchesBruteForce(t *testing.T) {
	admitted := func(prev, curr, limit, n, windowMs, at int64) bool {
		for at >= windowMs {
			prev, curr, at = curr, 0, at-windowMs
		}
		weight := 1.0 - float64(at)/float64(windowMs)
		return int64(float64(prev)*weight+float64(curr)) <= limit-n
	}
	for _, windowMs := range []int64{1, 7, 100} {
		for _, limit := range []int64{1, 3, 10} {
			for prev := int64(0); prev <= limit+2; prev++ { // above limit after a policy downgrade
				for curr := int64(0); curr <= limit+2; curr++ {
					for n := int64(1); n <= limit; n++ {
						for elapsed := int64(0); elapsed < windowMs; elapsed++ {
							if admitted(prev, curr, limit, n, windowMs, elapsed) {
								continue
							}
							want := int64(1)
							for !admitted(prev, curr, limit, n, windowMs, elapsed+want) {
								want++
							}
							if got := slidingCounterRetryMs(prev, curr, limit, n, windowMs, elapsed); got != want {
								t.Fatalf("prev=%d curr=%d limit=%d n=%d window=%d elapsed=%d: got %d, want %d",
									prev, curr, limit, n, windowMs, elapsed, got, want)
							}
						}
					}
				}
			}
		}
	}
}

func (m *Memory) entries() int {
	n := 0
	for _, s := range m.shards {
		s.mu.Lock()
		n += len(s.data)
		s.mu.Unlock()
	}
	return n
}

// Without the periodic sweep, every client ever seen would stay in memory.
func TestMemory_CleanupRemovesOnlyExpiredKeys(t *testing.T) {
	m := NewMemoryWithConfig(MemoryConfig{CleanupInterval: 5 * time.Millisecond})
	defer func() { _ = m.Close() }()
	for i := range 200 {
		req := TokenBucketRequest{Key: fmt.Sprint("short", i), Rate: 1, Capacity: 1, Cost: 1, TTL: time.Millisecond}
		if _, err := m.AllowTokenBucket(t.Context(), req); err != nil {
			t.Fatalf("AllowTokenBucket: %v", err)
		}
	}
	long := WindowRequest{Key: "long", Limit: 1, Window: 24 * time.Hour, Cost: 1}
	if _, err := m.AllowFixedWindow(t.Context(), long); err != nil {
		t.Fatalf("AllowFixedWindow: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); m.entries() != 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d entries left, want only the unexpired one", m.entries())
		}
	}
	if res, err := m.AllowFixedWindow(t.Context(), long); err != nil || res.Allowed {
		t.Errorf("unexpired key: res=%+v err=%v, want its quota still spent", res, err)
	}
}

// A full shard must drop keys that no longer matter before one that is still limiting a client.
func TestMemory_FullShardEvictsExpiredKeysFirst(t *testing.T) {
	m := NewMemoryWithConfig(MemoryConfig{MaxEntries: 3 * numShards, CleanupInterval: time.Hour})
	defer func() { _ = m.Close() }()
	var keys []string // four keys in one shard, which holds three
	for i := 0; len(keys) < 4; i++ {
		if k := fmt.Sprint("k", i); m.getShard(k) == m.shards[0] {
			keys = append(keys, k)
		}
	}
	allow := func(key string, window time.Duration) bool {
		t.Helper()
		res, err := m.AllowSlidingWindowLog(t.Context(), WindowRequest{Key: key, Limit: 1, Window: window, Cost: 1})
		if err != nil {
			t.Fatalf("AllowSlidingWindowLog: %v", err)
		}
		return res.Allowed
	}
	allow(keys[0], time.Hour)
	allow(keys[1], time.Millisecond)
	allow(keys[2], time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	allow(keys[3], 24*time.Hour)
	if n := m.entries(); n != 2 {
		t.Errorf("%d entries, want 2: every expired key makes room, not just one", n)
	}
	if allow(keys[0], time.Hour) {
		t.Error("an active key was evicted while an expired one was available")
	}
}

func TestMemory_HugeMaxEntriesIsNotATinyCap(t *testing.T) {
	m := NewMemoryWithConfig(MemoryConfig{MaxEntries: math.MaxInt})
	defer func() { _ = m.Close() }()
	if want := math.MaxInt/numShards + 1; m.maxPerShard != want {
		t.Errorf("maxPerShard = %d, want %d", m.maxPerShard, want)
	}
}
