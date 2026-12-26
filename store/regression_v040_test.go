package store

import (
	"context"
	"testing"
	"time"
)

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
