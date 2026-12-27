package redis

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bshome19/rateshield/store"
	goredis "github.com/redis/go-redis/v9"
)

// craftedKeys returns keys chosen to look like the ones the store derives from "x", plus "x" itself.
func craftedKeys(now time.Time, window time.Duration) []string {
	n := now.UnixMilli() / window.Milliseconds()
	keys := make([]string, 0, 37)
	for _, base := range []string{"x", "x}", "{x}", "{x", "x{"} {
		for _, suffix := range []string{"", "}", ":swl", ":swl:seq", fmt.Sprintf(":fw:%d", n), fmt.Sprintf(":swc:%d", n), fmt.Sprintf(":swc:%d", n-1)} {
			keys = append(keys, base+suffix)
		}
	}
	keys = append(keys, fnv1aHex("{x}"), fnv1aHex("{x}")+"}:{x}")
	slices.Sort(keys)
	return slices.Compact(keys)
}

var testPrefixes = []string{"app:", "{prod}:", "app:{prod}:", "a}", "a{"}

// A client that picks its own key must not be able to reach another key's data. Wrong types make Redis
// return an error, which FailOpen turns into a request without a limit.
func TestRedisStore_CraftedKeysStayApart(t *testing.T) {
	const window = 24 * time.Hour
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, prefix := range testPrefixes {
		mr := miniredis.RunT(t)
		mr.SetTime(now)
		s, err := New(Config{Client: goredis.NewClient(&goredis.Options{Addr: mr.Addr()}), Prefix: prefix})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		expect := func(key string, want bool) {
			t.Helper()
			for _, alg := range realAlgorithms {
				if res, err := alg.allow(t.Context(), s, key, 1, window, 1); err != nil || res.Allowed != want {
					t.Errorf("prefix %q, %s on %q: allowed=%v err=%v, want %v", prefix, alg.name, key, res.Allowed, err, want)
				}
			}
		}
		keys := craftedKeys(now, window)
		for _, key := range keys {
			expect(key, true)
		}
		for _, key := range keys {
			expect(key, false)
		}
		for _, key := range keys {
			if err := s.Reset(t.Context(), key); err != nil {
				t.Fatal(err)
			}
			for _, other := range keys {
				if other != key {
					expect(other, false)
				}
			}
			expect(key, true)
		}
	}
}

// Redis Cluster hashes the part between the first "{" and the next "}", or the whole key if that is empty.
func hashTag(key string) string {
	if i := strings.IndexByte(key, '{'); i >= 0 {
		if j := strings.IndexByte(key[i+1:], '}'); j > 0 {
			return key[i+1 : i+1+j]
		}
	}
	return key
}

func TestBaseKey_ClusterSlots(t *testing.T) {
	for _, prefix := range testPrefixes {
		s := &Redis{prefix: prefix, prefixHasTag: hasHashTag(prefix)}
		for _, key := range append(craftedKeys(time.Now(), time.Hour), "", "}", "{}", "}{") {
			base := s.baseKey(key)
			if !strings.HasSuffix(base, "}") { // or it could equal another key's base plus a suffix
				t.Errorf("prefix %q, key %q: %q does not end in }", prefix, key, base)
			}
			if hashTag(base) != hashTag(base+":swl:seq") {
				t.Errorf("prefix %q, key %q: %q and its :swl:seq key are on different slots", prefix, key, base)
			}
			if strings.Contains(prefix, "{prod}") && hashTag(base) != "prod" {
				t.Errorf("prefix %q, key %q: hash tag %q, want the prefix's", prefix, key, hashTag(base))
			}
		}
	}
	for prefix, want := range map[string]string{"app:": "app:{user:1}", "{prod}:": "{prod}:{user:1}"} {
		if got := (&Redis{prefix: prefix, prefixHasTag: hasHashTag(prefix)}).baseKey("user:1"); got != want {
			t.Errorf("prefix %q: key %q, want %q", prefix, got, want)
		}
	}
}

// scanCounter counts SCAN calls.
type scanCounter struct{ calls atomic.Int64 }

func (*scanCounter) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (*scanCounter) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

func (h *scanCounter) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if cmd.Name() == "scan" {
			h.calls.Add(1)
		}
		return next(ctx, cmd)
	}
}

func TestReset_ScansTheDatabaseOnce(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()
	for _, alg := range realAlgorithms {
		if _, err := alg.allow(t.Context(), s, "user", 1, time.Hour, 1); err != nil {
			t.Fatal(err)
		}
	}
	var scans scanCounter
	s.client.AddHook(&scans)
	if err := s.Reset(t.Context(), "user"); err != nil {
		t.Fatal(err)
	}
	if got := scans.calls.Load(); got != 1 { // miniredis returns this little data in one call
		t.Errorf("Reset made %d SCAN calls, want 1", got)
	}
	if left := mr.Keys(); len(left) != 0 {
		t.Errorf("Reset left %q", left)
	}
}

// Rounding must not make RetryAfter end just before the token is there.
func TestRedisStore_TokenBucketRetryAfterIsLongEnough(t *testing.T) {
	s, mr := createTestRedisStore(t)
	defer func() { _ = s.Close() }()
	defer mr.Close()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	short := 0
	for k := 1; k <= 3000; k++ {
		// A rate at which one token takes k milliseconds, or a rounding error more.
		rate := 1000 / float64(k)
		if (float64(k)/1000)*rate >= 1 {
			continue
		}
		short++
		mr.SetTime(start)
		req := store.TokenBucketRequest{Key: fmt.Sprint(k), Rate: rate, Capacity: 1, Cost: 1, TTL: time.Hour}
		if res, err := s.AllowTokenBucket(t.Context(), req); err != nil || !res.Allowed {
			t.Fatalf("first request: %+v, %v", res, err)
		}
		denied, err := s.AllowTokenBucket(t.Context(), req)
		if err != nil || denied.Allowed {
			t.Fatalf("second request: %+v, %v", denied, err)
		}
		mr.SetTime(start.Add(denied.RetryAfter))
		if res, err := s.AllowTokenBucket(t.Context(), req); err != nil || !res.Allowed {
			t.Errorf("rate %v: denied after waiting RetryAfter=%v (err=%v)", rate, denied.RetryAfter, err)
		}
	}
	if short == 0 {
		t.Fatal("no rate exercises the rounding")
	}
}
