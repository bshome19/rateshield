package redis

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bshome19/rateshield/store"
	goredis "github.com/redis/go-redis/v9"
)

func createTestRedisStore(t *testing.T) (*Redis, *miniredis.Miniredis) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}

	client := goredis.NewClient(&goredis.Options{
		Addr: mr.Addr(),
	})

	redisStore, err := New(Config{
		Client: client,
		Prefix: "test_rateshield:",
	})
	if err != nil {
		mr.Close()
		t.Fatalf("failed to create redis store: %v", err)
	}

	return redisStore, mr
}

func TestRedisStore_Reset(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	req := store.WindowRequest{Key: "user1", Limit: 1, Window: 24 * time.Hour, Cost: 1}
	for i, want := range []bool{true, false} {
		if res, err := s.AllowFixedWindow(t.Context(), req); err != nil || res.Allowed != want {
			t.Fatalf("request %d: res=%+v err=%v, want allowed=%v", i+1, res, err, want)
		}
	}
	if err := s.Reset(t.Context(), "user1"); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if res, err := s.AllowFixedWindow(t.Context(), req); err != nil || !res.Allowed {
		t.Fatalf("after Reset: res=%+v err=%v, want allowed", res, err)
	}
}

func TestRedisStore_RejectsCostBelowOne(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	for _, alg := range realAlgorithms {
		for _, cost := range []int64{0, -1} {
			if res, err := alg.allow(t.Context(), s, "k", 5, time.Minute, cost); !errors.Is(err, store.ErrInvalidCost) || res.Allowed {
				t.Errorf("%s cost %d: res=%+v err=%v, want ErrInvalidCost", alg.name, cost, res, err)
			}
		}
	}
	if keys := mr.Keys(); len(keys) != 0 {
		t.Errorf("rejected requests wrote %q", keys)
	}
}

func TestRedisStore_AtomicAlgorithms(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	ctx := context.Background()

	// Token Bucket
	tbRes, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "tb_key", Rate: 10.0, Capacity: 5, Cost: 1, TTL: time.Minute})
	if err != nil {
		t.Fatalf("AllowTokenBucket failed: %v", err)
	}
	if !tbRes.Allowed {
		t.Error("Expected token bucket allowed")
	}

	// Fixed Window
	fwRes, err := s.AllowFixedWindow(ctx, store.WindowRequest{Key: "fw_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil {
		t.Fatalf("AllowFixedWindow failed: %v", err)
	}
	if !fwRes.Allowed {
		t.Error("Expected fixed window allowed")
	}

	// Sliding Window Counter
	swcRes, err := s.AllowSlidingWindowCounter(ctx, store.WindowRequest{Key: "swc_key", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute})
	if err != nil {
		t.Fatalf("AllowSlidingWindowCounter failed: %v", err)
	}
	if !swcRes.Allowed {
		t.Error("Expected sliding window counter allowed")
	}

	// Sliding Window Log with n > 1 (verifies batched INCRBY sequence generation)
	swlRes, err := s.AllowSlidingWindowLog(ctx, store.WindowRequest{Key: "swl_key", Limit: 5, Window: time.Minute, Cost: 3, TTL: time.Minute})
	if err != nil {
		t.Fatalf("AllowSlidingWindowLog failed: %v", err)
	}
	if !swlRes.Allowed || swlRes.Remaining != 2 {
		t.Errorf("Expected sliding window log allowed with remaining=2, got %+v", swlRes)
	}
	swlDenied, err := s.AllowSlidingWindowLog(ctx, store.WindowRequest{Key: "swl_key", Limit: 5, Window: time.Minute, Cost: 3, TTL: time.Minute})
	if err != nil || swlDenied.Allowed {
		t.Errorf("Expected second swl request denied, got res=%+v err=%v", swlDenied, err)
	}
}

func TestRedisStore_ClusterHashTagsAndCollisionSafety(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	ctx := context.Background()
	if got := s.baseKey("user:42"); got != "test_rateshield:{user:42}" {
		t.Fatalf("expected hash-tagged key, got %q", got)
	}
	if got := s.baseKey(""); strings.Contains(got, "{}") || !strings.Contains(got, "{") {
		t.Fatalf("expected non-empty hash tag for empty key, got %q", got)
	}

	k1 := s.baseKey("user:{42}")
	k2 := s.baseKey("user:42")
	if k1 == k2 {
		t.Fatalf("expected braced and unbraced keys not to collide: %q == %q", k1, k2)
	}
	if !strings.Contains(k1, "{") || !strings.Contains(k1, "}") {
		t.Fatalf("expected hash tag braces in %q", k1)
	}

	// Verify auxiliary keys share the exact same hash tag
	if _, err := s.AllowSlidingWindowCounter(ctx, store.WindowRequest{Key: "tenant-a", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil {
		t.Fatalf("AllowSlidingWindowCounter: %v", err)
	}
	for _, k := range mr.Keys() {
		if !strings.HasPrefix(k, "test_rateshield:{tenant-a}") {
			t.Errorf("expected key %q to share hash tag {tenant-a}", k)
		}
	}

	// Reset with glob metacharacters in key must only delete that key's auxiliary keys
	if _, err := s.AllowFixedWindow(ctx, store.WindowRequest{Key: "user:*", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil {
		t.Fatalf("AllowFixedWindow glob key: %v", err)
	}
	if err := s.Reset(ctx, "user:*"); err != nil {
		t.Fatalf("Reset glob key: %v", err)
	}
	for _, k := range mr.Keys() {
		if strings.Contains(k, "user:*") {
			t.Errorf("expected glob key %q to be deleted by Reset", k)
		}
	}
	if len(mr.Keys()) == 0 {
		t.Errorf("Reset on user:* unexpectedly deleted unrelated tenant-a keys")
	}
}

func TestRedisStore_UsesAuthoritativeRedisTime(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	base := time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC)
	mr.SetTime(base)

	ctx := context.Background()
	// Exhaust a 1-request/10s fixed window at Redis time t=10s.
	res, err := s.AllowFixedWindow(ctx, store.WindowRequest{Key: "clock-skew", Limit: 1, Window: 10 * time.Second, Cost: 1, TTL: 20 * time.Second})
	if err != nil || !res.Allowed {
		t.Fatalf("expected first request allowed, got res=%+v err=%v", res, err)
	}
	res, err = s.AllowFixedWindow(ctx, store.WindowRequest{Key: "clock-skew", Limit: 1, Window: 10 * time.Second, Cost: 1, TTL: 20 * time.Second})
	if err != nil || res.Allowed {
		t.Fatalf("expected second request denied, got res=%+v err=%v", res, err)
	}

	// Advance Redis TIME into the next window (client clock does not change).
	mr.SetTime(base.Add(12 * time.Second))
	res, err = s.AllowFixedWindow(ctx, store.WindowRequest{Key: "clock-skew", Limit: 1, Window: 10 * time.Second, Cost: 1, TTL: 20 * time.Second})
	if err != nil || !res.Allowed {
		t.Fatalf("expected request allowed after Redis TIME crossed window boundary, got res=%+v err=%v", res, err)
	}
}

func TestRedisStore_RespectsCanceledContext(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "k", Rate: 10, Capacity: 10, Cost: 1, TTL: time.Minute}); err == nil {
		t.Fatalf("expected canceled context error")
	}
}

func TestNew_NilClient(t *testing.T) {
	_, err := New(Config{Client: nil})
	if err == nil {
		t.Error("Expected error when Client is nil")
	}
}

func TestRedisStore_IdempotentCloseAndSkipCloseClient(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer mr.Close()

	if err := s.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close must be idempotent, got %v", err)
	}

	mr2, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis run: %v", err)
	}
	defer mr2.Close()

	sharedClient := goredis.NewClient(&goredis.Options{Addr: mr2.Addr()})
	defer func() { _ = sharedClient.Close() }()

	sharedStore, err := New(Config{
		Client:          sharedClient,
		SkipCloseClient: true,
	})
	if err != nil {
		t.Fatalf("New SkipCloseClient: %v", err)
	}
	if err := sharedStore.Close(); err != nil {
		t.Fatalf("SkipCloseClient Close failed: %v", err)
	}
	if err := sharedClient.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("expected shared Redis client to remain open when SkipCloseClient=true, got %v", err)
	}
}

func TestRedisStore_HardeningRegressions(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	ctx := context.Background()

	// TokenBucket rejects NaN / Inf rates.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "badrate", Rate: bad, Capacity: 5, Cost: 1, TTL: time.Minute}); err == nil {
			t.Errorf("expected error for invalid token bucket rate %v", bad)
		}
	}

	// FixedWindow with requested > limit must NOT create zombie keys or overflow INCRBY.
	res, err := s.AllowFixedWindow(ctx, store.WindowRequest{Key: "fw_huge", Limit: 5, Window: time.Minute, Cost: math.MaxInt64, TTL: time.Minute})
	if err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost denied cleanly without error, got res=%+v err=%v", res, err)
	}
	for _, k := range mr.Keys() {
		if strings.Contains(k, "fw_huge") {
			t.Errorf("expected denied FixedWindow request not to create zombie key %q", k)
		}
	}

	// TokenBucket denied without refill must not extend TTL.
	mr.SetTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if res, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "tb_nottl", Rate: 1, Capacity: 1, Cost: 1, TTL: 30 * time.Second}); err != nil || !res.Allowed {
		t.Fatalf("tb_nottl seed failed: res=%+v err=%v", res, err)
	}
	mr.FastForward(100 * time.Millisecond) // not enough to refill; wait — check no TTL extension below:
	initialTTL := mr.TTL(s.baseKey("tb_nottl"))
	if res, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "tb_nottl", Rate: 1, Capacity: 1, Cost: 1, TTL: 10 * time.Minute}); err != nil || res.Allowed {
		t.Fatalf("expected second tb_nottl denied, got res=%+v err=%v", res, err)
	}
	afterTTL := mr.TTL(s.baseKey("tb_nottl"))
	if afterTTL > initialTTL {
		t.Fatalf("denied TokenBucket request extended TTL from %v to %v", initialTTL, afterTTL)
	}

	// Reset with braces in prefix must NOT delete sibling keys (e.g., "user" vs "user:other").
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	defer func() { _ = client.Close() }()
	bracedStore, err := New(Config{
		Client:          client,
		Prefix:          "app:{prod}:",
		SkipCloseClient: true,
	})
	if err != nil {
		t.Fatalf("New braced prefix: %v", err)
	}
	if _, err := bracedStore.AllowFixedWindow(ctx, store.WindowRequest{Key: "user", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil {
		t.Fatalf("AllowFixedWindow user: %v", err)
	}
	if _, err := bracedStore.AllowFixedWindow(ctx, store.WindowRequest{Key: "user:other", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil {
		t.Fatalf("AllowFixedWindow user:other: %v", err)
	}
	if err := bracedStore.Reset(ctx, "user"); err != nil {
		t.Fatalf("Reset user: %v", err)
	}
	foundSibling := false
	for _, k := range mr.Keys() {
		if strings.HasPrefix(k, "app:{prod}:{user}:fw:") {
			t.Errorf("expected key %q to be deleted by Reset(user)", k)
		}
		if strings.HasPrefix(k, "app:{prod}:{user:other}:fw:") {
			foundSibling = true
		}
	}
	if !foundSibling {
		t.Errorf("Reset(user) with braced prefix deleted sibling key user:other")
	}
}

func TestRedisStore_SlidingWindowLog_MaxInt64(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	ctx := context.Background()
	// Seed one entry, then request math.MaxInt64: must NOT pass scientific notation to ZRANGE.
	if res, err := s.AllowSlidingWindowLog(ctx, store.WindowRequest{Key: "swl_max", Limit: 5, Window: time.Minute, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("seed AllowSlidingWindowLog failed: res=%+v err=%v", res, err)
	}
	res, err := s.AllowSlidingWindowLog(ctx, store.WindowRequest{Key: "swl_max", Limit: 5, Window: time.Minute, Cost: math.MaxInt64, TTL: time.Minute})
	if err != nil {
		t.Fatalf("AllowSlidingWindowLog(MaxInt64) returned unexpected error: %v", err)
	}
	if res.Allowed {
		t.Fatalf("expected AllowSlidingWindowLog(MaxInt64) to be denied")
	}
	if res.RetryAfter <= 0 {
		t.Fatalf("expected positive RetryAfter, got %v", res.RetryAfter)
	}
}

func TestRedisStore_TokenBucket_TinyRate(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()

	ctx := context.Background()
	const tinyRate = 1e-12
	if res, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "tb_tiny", Rate: tinyRate, Capacity: 1, Cost: 1, TTL: time.Minute}); err != nil || !res.Allowed {
		t.Fatalf("seed AllowTokenBucket(tinyRate) failed: res=%+v err=%v", res, err)
	}

	before := time.Now()
	res, err := s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: "tb_tiny", Rate: tinyRate, Capacity: 1, Cost: 1, TTL: time.Minute})
	if err != nil {
		t.Fatalf("AllowTokenBucket(tinyRate) returned unexpected error: %v", err)
	}
	if res.Allowed {
		t.Fatalf("expected second AllowTokenBucket(tinyRate) request to be denied")
	}
	if res.RetryAfter < 0 {
		t.Fatalf("expected non-negative RetryAfter, got %v", res.RetryAfter)
	}
	if res.ResetAt.Before(before) {
		t.Fatalf("expected ResetAt >= %v, got %v", before, res.ResetAt)
	}

	if got := clampMillisToDuration(-1); got != 0 {
		t.Fatalf("clampMillisToDuration(-1) = %v, want 0", got)
	}
	if got := clampMillisToDuration(maxDurationMs + 1); got != time.Duration(math.MaxInt64) {
		t.Fatalf("clampMillisToDuration(overflow) = %v, want MaxInt64", got)
	}
}

// RetryAfter must be the earliest wait after which the same request succeeds:
// one millisecond sooner is still denied.
func TestRedisStore_SlidingWindowCounterRetryAfterIsExact(t *testing.T) {
	const window = 10 * time.Second
	windowStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		prev, curr int64
		offset     time.Duration
		cost       int64
	}{
		{"current window full", 0, 10, time.Second, 1},
		{"current window full, costly request", 0, 10, time.Second, 5},
		{"blocked by previous window only", 10, 0, time.Second, 5},
		{"blocked by both windows", 10, 3, 4 * time.Second, 5},
		{"needs the whole limit", 0, 10, 2 * time.Second, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, mr := createTestRedisStore(t)
			defer func() { _ = s.Close() }()
			defer mr.Close()
			ctx := context.Background()
			allow := func(at time.Time, n int64) store.EvalResult {
				t.Helper()
				mr.SetTime(at)
				res, err := s.AllowSlidingWindowCounter(ctx, store.WindowRequest{Key: "k", Limit: 10, Window: window, Cost: n})
				if err != nil {
					t.Fatalf("AllowSlidingWindowCounter: %v", err)
				}
				return res
			}

			if tt.prev > 0 && !allow(windowStart.Add(-window), tt.prev).Allowed {
				t.Fatal("seeding previous window denied")
			}
			now := windowStart.Add(tt.offset)
			if tt.curr > 0 && !allow(now, tt.curr).Allowed {
				t.Fatal("seeding current window denied")
			}

			denied := allow(now, tt.cost)
			if denied.Allowed || denied.RetryAfter <= 0 {
				t.Fatalf("expected denial with RetryAfter, got %+v", denied)
			}
			if res := allow(now.Add(denied.RetryAfter-time.Millisecond), tt.cost); res.Allowed {
				t.Errorf("RetryAfter=%v is too long: allowed 1ms earlier", denied.RetryAfter)
			}
			if res := allow(now.Add(denied.RetryAfter), tt.cost); !res.Allowed {
				t.Errorf("RetryAfter=%v is too short: %+v", denied.RetryAfter, res)
			}
		})
	}
}

// Cluster and Ring clients spread keys over several servers, so Reset has to look on each of them.
func TestRedisStore_ResetOnClusterAndRing(t *testing.T) {
	a, b := miniredis.RunT(t), miniredis.RunT(t)
	clients := map[string]goredis.UniversalClient{
		"cluster": goredis.NewClusterClient(&goredis.ClusterOptions{Addrs: []string{a.Addr()}}),
		"ring":    goredis.NewRing(&goredis.RingOptions{Addrs: map[string]string{"a": a.Addr(), "b": b.Addr()}}),
	}
	for name, client := range clients {
		s, err := New(Config{Client: client, Prefix: name + ":"})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })
		for _, alg := range realAlgorithms {
			for i := range 10 {
				key := fmt.Sprint(alg.name, i)
				for j, want := range []bool{true, false} {
					if res, err := alg.allow(t.Context(), s, key, 1, 24*time.Hour, 1); err != nil || res.Allowed != want {
						t.Fatalf("%s %s request %d: res=%+v err=%v, want allowed=%v", name, key, j+1, res, err, want)
					}
				}
			}
			for i := range 9 {
				if err := s.Reset(t.Context(), fmt.Sprint(alg.name, i)); err != nil {
					t.Fatalf("%s Reset: %v", name, err)
				}
			}
			for i := range 10 {
				key := fmt.Sprint(alg.name, i)
				if res, err := alg.allow(t.Context(), s, key, 1, 24*time.Hour, 1); err != nil || res.Allowed != (i < 9) {
					t.Errorf("%s %s after Reset: res=%+v err=%v, want allowed=%v", name, key, res, err, i < 9)
				}
			}
		}
	}
}

// Callers choose between failing open and closed, so an outage must surface as an error everywhere.
func TestRedisStore_ReturnsErrorsWhenRedisIsDown(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	clients := map[string]goredis.UniversalClient{
		"single":  goredis.NewClient(&goredis.Options{Addr: addr, MaxRetries: -1, DialerRetries: 1, DialTimeout: 200 * time.Millisecond}),
		"cluster": goredis.NewClusterClient(&goredis.ClusterOptions{Addrs: []string{addr}, MaxRedirects: -1, MaxRetries: -1, DialerRetries: 1, DialTimeout: 200 * time.Millisecond}),
	}
	mr.Close()
	for name, client := range clients {
		s, err := New(Config{Client: client})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })
		for _, alg := range realAlgorithms {
			if res, err := alg.allow(t.Context(), s, "k", 1, time.Minute, 1); err == nil || res.Allowed {
				t.Errorf("%s %s: res=%+v err=%v, want an error", name, alg.name, res, err)
			}
		}
		if err := s.Reset(t.Context(), "k"); err == nil {
			t.Errorf("%s: Reset reported success", name)
		}
	}
}

func TestParseEvalResult_RejectsUnexpectedReplies(t *testing.T) {
	for _, raw := range []any{nil, "OK", []any{int64(1)}, []any{int64(1), "2", int64(3), int64(4)}} {
		if res, err := parseEvalResult(raw, time.Now()); err == nil || res.Allowed {
			t.Errorf("reply %v: res=%+v err=%v, want an error", raw, res, err)
		}
	}
}
