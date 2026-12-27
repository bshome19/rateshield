package redis

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
	goredis "github.com/redis/go-redis/v9"
)

// These tests run against real Redis servers and are skipped unless the matching variable
// is set. Run them with `make test-redis`, which starts disposable servers in Docker.
const (
	envRedisAddr    = "RATESHIELD_TEST_REDIS_ADDR"          // host:port of a standalone server
	envClusterAddrs = "RATESHIELD_TEST_REDIS_CLUSTER_ADDRS" // comma-separated cluster nodes
)

var integrationPrefixSeq atomic.Int64

// forEachRealRedis runs fn against each configured deployment. Every call gets its own key
// prefix and removes only the keys under it.
func forEachRealRedis(t *testing.T, fn func(t *testing.T, s *Redis)) {
	t.Helper()
	deployments := []struct {
		name, env string
		connect   func(addrs string) goredis.UniversalClient
	}{
		{"standalone", envRedisAddr, func(addr string) goredis.UniversalClient {
			return goredis.NewClient(&goredis.Options{Addr: addr})
		}},
		{"cluster", envClusterAddrs, func(addrs string) goredis.UniversalClient {
			return goredis.NewClusterClient(&goredis.ClusterOptions{Addrs: strings.Split(addrs, ",")})
		}},
	}
	for _, d := range deployments {
		t.Run(d.name, func(t *testing.T) {
			addrs := os.Getenv(d.env)
			if addrs == "" {
				t.Skipf("%s is not set", d.env)
			}
			prefix := fmt.Sprintf("rateshield_it_%d_%d:", time.Now().UnixNano(), integrationPrefixSeq.Add(1))
			s, err := New(Config{Client: d.connect(addrs), Prefix: prefix})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() {
				for _, k := range realKeys(t, s, prefix) {
					if err := s.client.Unlink(context.Background(), k).Err(); err != nil {
						t.Errorf("cleanup of %q: %v", k, err)
					}
				}
				_ = s.Close()
			})
			if err := s.client.Ping(t.Context()).Err(); err != nil {
				t.Fatalf("Redis at %s is unreachable: %v", addrs, err)
			}
			fn(t, s)
		})
	}
}

// realKeys lists keys starting with prefix, across all masters of a cluster.
func realKeys(t *testing.T, s *Redis, prefix string) []string {
	t.Helper()
	ctx := context.Background()
	pattern := escapeGlob(prefix) + "*"
	var (
		mu   sync.Mutex
		keys []string
	)
	scan := func(ctx context.Context, c *goredis.Client) error {
		found, err := scanMatching(ctx, c, pattern)
		mu.Lock()
		defer mu.Unlock()
		keys = append(keys, found...)
		return err
	}
	var err error
	switch c := s.client.(type) {
	case *goredis.ClusterClient:
		err = c.ForEachMaster(ctx, scan)
	case *goredis.Client:
		err = scan(ctx, c)
	default:
		t.Fatalf("unsupported client %T", c)
	}
	if err != nil {
		t.Fatalf("scanning %q: %v", pattern, err)
	}
	return keys
}

// awaitWindowRoom sleeps, if needed, until at least room is left in the current window
// by the Redis clock, so that a test does not straddle a window boundary.
func awaitWindowRoom(t *testing.T, s *Redis, window, room time.Duration) {
	t.Helper()
	now, err := s.client.Time(t.Context()).Result()
	if err != nil {
		t.Fatalf("TIME: %v", err)
	}
	left := window - time.Duration(now.UnixNano()%int64(window))
	if left < room {
		time.Sleep(left + 5*time.Millisecond)
	}
}

type realAlgorithm struct {
	name string
	// allow spends n from a quota of limit per window.
	allow func(ctx context.Context, s *Redis, key string, limit int64, window time.Duration, n int64) (store.EvalResult, error)
}

var realAlgorithms = []realAlgorithm{
	{"token_bucket", func(ctx context.Context, s *Redis, key string, limit int64, window time.Duration, n int64) (store.EvalResult, error) {
		return s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: key, Rate: float64(limit) / window.Seconds(), Capacity: limit, Cost: n, TTL: 2 * window})
	}},
	{"fixed_window", func(ctx context.Context, s *Redis, key string, limit int64, window time.Duration, n int64) (store.EvalResult, error) {
		return s.AllowFixedWindow(ctx, store.WindowRequest{Key: key, Limit: limit, Window: window, Cost: n})
	}},
	{"sliding_window_counter", func(ctx context.Context, s *Redis, key string, limit int64, window time.Duration, n int64) (store.EvalResult, error) {
		return s.AllowSlidingWindowCounter(ctx, store.WindowRequest{Key: key, Limit: limit, Window: window, Cost: n})
	}},
	{"sliding_window_log", func(ctx context.Context, s *Redis, key string, limit int64, window time.Duration, n int64) (store.EvalResult, error) {
		return s.AllowSlidingWindowLog(ctx, store.WindowRequest{Key: key, Limit: limit, Window: window, Cost: n})
	}},
}

func TestIntegration_ConcurrentRequestsNeverExceedLimit(t *testing.T) {
	const (
		limit    = 100
		requests = 400
		window   = 24 * time.Hour // long enough that nothing refills during the test
	)
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		for _, alg := range realAlgorithms {
			t.Run(alg.name, func(t *testing.T) {
				awaitWindowRoom(t, s, window, 10*time.Second)
				var allowed atomic.Int64
				var wg sync.WaitGroup
				for range requests {
					wg.Go(func() {
						res, err := alg.allow(t.Context(), s, alg.name, limit, window, 1)
						if err != nil {
							t.Errorf("allow: %v", err)
						} else if res.Allowed {
							allowed.Add(1)
						}
					})
				}
				wg.Wait()
				if got := allowed.Load(); got != limit {
					t.Errorf("allowed %d of %d requests, want exactly %d", got, requests, limit)
				}
			})
		}
	})
}

// A client that waits for RetryAfter must be admitted, using the real Redis clock.
func TestIntegration_RetryAfterIsLongEnough(t *testing.T) {
	const (
		limit  = 10
		window = 2 * time.Second
	)
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		for _, alg := range realAlgorithms {
			for _, cost := range []int64{1, 5} {
				t.Run(fmt.Sprintf("%s/cost_%d", alg.name, cost), func(t *testing.T) {
					t.Parallel()
					key := fmt.Sprintf("%s-%d", alg.name, cost)
					awaitWindowRoom(t, s, window, window/2)
					if res, err := alg.allow(t.Context(), s, key, limit, window, limit); err != nil || !res.Allowed || res.Remaining != 0 {
						t.Fatalf("spending the whole quota: res=%+v err=%v", res, err)
					}
					denied, err := alg.allow(t.Context(), s, key, limit, window, cost)
					if err != nil || denied.Allowed {
						t.Fatalf("expected denial, got res=%+v err=%v", denied, err)
					}
					if denied.RetryAfter <= 0 || denied.RetryAfter > 2*window {
						t.Fatalf("RetryAfter = %v, want within (0, %v]", denied.RetryAfter, 2*window)
					}
					time.Sleep(denied.RetryAfter)
					if res, err := alg.allow(t.Context(), s, key, limit, window, cost); err != nil || !res.Allowed {
						t.Errorf("denied after waiting RetryAfter=%v: res=%+v err=%v", denied.RetryAfter, res, err)
					}
				})
			}
		}
	})
}

// Every key must expire, or idle clients would fill Redis.
func TestIntegration_KeysExpire(t *testing.T) {
	const window = time.Hour
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		for _, alg := range realAlgorithms {
			for range 2 {
				if _, err := alg.allow(t.Context(), s, alg.name, 10, window, 1); err != nil {
					t.Fatalf("%s: %v", alg.name, err)
				}
			}
			keys := realKeys(t, s, s.baseKey(alg.name))
			if len(keys) == 0 {
				t.Fatalf("%s: no keys stored", alg.name)
			}
			for _, k := range keys {
				ttl, err := s.client.PTTL(t.Context(), k).Result()
				if err != nil {
					t.Fatalf("PTTL %q: %v", k, err)
				}
				// Allow a minute of slack for a slow test machine.
				if ttl < 2*window-time.Minute || ttl > 2*window {
					t.Errorf("%s: PTTL of %q = %v, want about %v", alg.name, k, ttl, 2*window)
				}
			}
		}
	})
}

// Real Redis validates script arguments more strictly than miniredis.
func TestIntegration_ExtremeValues(t *testing.T) {
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		for _, alg := range realAlgorithms {
			if res, err := alg.allow(t.Context(), s, "seed-"+alg.name, 5, time.Hour, 1); err != nil || !res.Allowed {
				t.Fatalf("%s: seeding: res=%+v err=%v", alg.name, res, err)
			}
			res, err := alg.allow(t.Context(), s, "seed-"+alg.name, 5, time.Hour, math.MaxInt64)
			if err != nil || res.Allowed || res.RetryAfter <= 0 {
				t.Errorf("%s: MaxInt64 cost: res=%+v err=%v", alg.name, res, err)
			}
		}

		// The core raises the TTL of very slow buckets to MaxInt64.
		for _, wantAllowed := range []bool{true, false} {
			res, err := s.AllowTokenBucket(t.Context(), store.TokenBucketRequest{Key: "slow", Rate: 1e-12, Capacity: 1, Cost: 1, TTL: math.MaxInt64})
			if err != nil || res.Allowed != wantAllowed {
				t.Errorf("slow bucket: res=%+v err=%v, want allowed=%v", res, err, wantAllowed)
			}
		}
		if ttl, err := s.client.PTTL(t.Context(), s.baseKey("slow")).Result(); err != nil || ttl <= 0 {
			t.Errorf("slow bucket: PTTL=%v err=%v, want a positive TTL", ttl, err)
		}
	})
}

func TestIntegration_ResetRemovesOnlyItsOwnKey(t *testing.T) {
	const window = 24 * time.Hour
	keys := []string{"user", "user:other", "user:*", "user:[a]", "user:{42}", ""}
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		awaitWindowRoom(t, s, window, 10*time.Second)
		spend := func(key string) {
			for _, alg := range realAlgorithms {
				if res, err := alg.allow(t.Context(), s, key, 1, window, 1); err != nil || !res.Allowed {
					t.Fatalf("%s on %q: res=%+v err=%v", alg.name, key, res, err)
				}
			}
		}
		for _, key := range keys {
			spend(key)
		}
		for _, key := range keys {
			before := len(realKeys(t, s, s.prefix))
			if err := s.Reset(t.Context(), key); err != nil {
				t.Fatalf("Reset(%q): %v", key, err)
			}
			// One token bucket hash, one key per window algorithm, and the log's sequence.
			if removed := before - len(realKeys(t, s, s.prefix)); removed != 5 {
				t.Errorf("Reset(%q) removed %d keys, want 5", key, removed)
			}
			spend(key) // the quota is available again
		}
	})
}

// Keys must spread over the cluster, with every key of one client on the same slot.
func TestIntegration_ClusterKeyPlacement(t *testing.T) {
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		cluster, ok := s.client.(*goredis.ClusterClient)
		if !ok {
			t.Skip("cluster only")
		}
		slots := make(map[int64]bool)
		for i := range 30 {
			key := fmt.Sprintf("client-%d", i)
			for _, alg := range realAlgorithms {
				if _, err := alg.allow(t.Context(), s, key, 10, time.Hour, 1); err != nil {
					t.Fatalf("%s on %q: %v", alg.name, key, err)
				}
			}
			want, err := cluster.ClusterKeySlot(t.Context(), s.baseKey(key)).Result()
			if err != nil {
				t.Fatalf("CLUSTER KEYSLOT: %v", err)
			}
			slots[want] = true
			for _, k := range realKeys(t, s, s.baseKey(key)) {
				if got, err := cluster.ClusterKeySlot(t.Context(), k).Result(); err != nil || got != want {
					t.Errorf("slot of %q = %d (err=%v), want %d", k, got, err, want)
				}
			}
		}
		if len(slots) < 2 {
			t.Errorf("30 clients landed on %d slot(s), want them spread out", len(slots))
		}

		mastersWithKeys := atomic.Int64{}
		if err := cluster.ForEachMaster(t.Context(), func(ctx context.Context, c *goredis.Client) error {
			found, err := scanMatching(ctx, c, escapeGlob(s.prefix)+"*")
			if len(found) > 0 {
				mastersWithKeys.Add(1)
			}
			return err
		}); err != nil {
			t.Fatalf("ForEachMaster: %v", err)
		}
		if got := mastersWithKeys.Load(); got < 2 {
			t.Errorf("keys are on %d master(s), want at least 2", got)
		}
	})
}

// Keys that imitate the store's own must be ordinary keys on real Redis too, also under a prefix with a hash tag.
func TestIntegration_CraftedKeysStayApart(t *testing.T) {
	const window = 24 * time.Hour
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		awaitWindowRoom(t, s, window, 10*time.Second)
		tagged, err := New(Config{Client: s.client, Prefix: s.prefix + "{prod}:", SkipCloseClient: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []*Redis{s, tagged} {
			keys := craftedKeys(time.Now(), window)
			for _, want := range []bool{true, false} {
				for _, key := range keys {
					for _, alg := range realAlgorithms {
						if res, err := alg.allow(t.Context(), s, key, 1, window, 1); err != nil || res.Allowed != want {
							t.Errorf("prefix %q, %s on %q: allowed=%v err=%v, want %v", s.prefix, alg.name, key, res.Allowed, err, want)
						}
					}
				}
			}
			for _, key := range keys {
				if err := s.Reset(t.Context(), key); err != nil {
					t.Fatal(err)
				}
			}
			if left := realKeys(t, s, s.prefix); len(left) != 0 {
				t.Errorf("prefix %q: Reset left %q", s.prefix, left)
			}
		}
	})
}

// Differently named limits for one key live in different cluster slots, so each needs its own call.
func TestIntegration_MultiEnforcesEveryLimit(t *testing.T) {
	forEachRealRedis(t, func(t *testing.T, s *Redis) {
		newLimiter := func(name string, limit int64) rateshield.Limiter {
			lim, err := rateshield.New(rateshield.WithName(name), rateshield.WithStore(s),
				rateshield.WithAlgorithm(rateshield.SlidingWindowLogAlgorithm),
				rateshield.WithLimit(limit), rateshield.WithWindow(time.Hour))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			return lim
		}
		short, long := newLimiter("short", 3), newLimiter("long", 10)
		m, err := rateshield.NewMulti(short, long)
		if err != nil {
			t.Fatalf("NewMulti: %v", err)
		}
		for i := range 6 {
			res, err := m.Allow(t.Context(), "user")
			if err != nil || res.Allowed != (i < 3) || res.Limit != 3 {
				t.Fatalf("request %d: res=%+v err=%v, want allowed=%v with limit 3", i+1, res, err, i < 3)
			}
		}
		if res, err := long.Allow(t.Context(), "user"); err != nil || res.Remaining != 6 {
			t.Fatalf("long limit: res=%+v err=%v, want 6 remaining, unaffected by the denials", res, err)
		}
		if err := m.Reset(t.Context(), "user"); err != nil {
			t.Fatalf("Reset: %v", err)
		}
		if res, err := m.Allow(t.Context(), "user"); err != nil || !res.Allowed || res.Remaining != 2 {
			t.Fatalf("after Reset: res=%+v err=%v, want allowed with 2 remaining", res, err)
		}
	})
}
