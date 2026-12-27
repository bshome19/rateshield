package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bshome19/rateshield"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

// Bursting just after the default one-hour TTL must not refill a 100/day bucket.
func TestE2E_RedisDailyQuotaSurvivesDefaultTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mr.SetTime(base)
	st, err := rstore.New(rstore.Config{Client: redis.NewClient(&redis.Options{Addr: mr.Addr()})})
	if err != nil {
		t.Fatalf("redis store: %v", err)
	}
	lim, err := rateshield.New(
		rateshield.WithRate(100.0/86400),
		rateshield.WithCapacity(100),
		rateshield.WithStore(st),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = lim.Close() }()

	const step = 61 * time.Minute
	allowed := 0
	for i := 0; i < 20; i++ {
		if i > 0 {
			mr.FastForward(step)
		}
		mr.SetTime(base.Add(time.Duration(i) * step))
		for j := 0; j < 120; j++ {
			res, err := lim.Allow(context.Background(), "user")
			if err != nil {
				t.Fatalf("Allow: %v", err)
			}
			if res.Allowed {
				allowed++
			}
		}
	}
	// 100 initial tokens plus 100/day over 19 steps of 61 minutes (~80.5).
	if allowed > 181 {
		t.Fatalf("allowed %d requests, want at most 181", allowed)
	}
}
