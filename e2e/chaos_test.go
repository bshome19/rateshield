package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bshome19/rateshield/algorithms"
	"github.com/bshome19/rateshield/store"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

// TestE2E_ChaosRedisOutageFailover tests Redis crash mid-traffic, failover, and recovery (open -> half-open -> closed).
func TestE2E_ChaosRedisOutageFailover(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}
	addr := mr.Addr()

	rClient := redis.NewClient(&redis.Options{
		Addr:        addr,
		DialTimeout: 100 * time.Millisecond,
		ReadTimeout: 100 * time.Millisecond,
		MaxRetries:  0,
	})
	primaryStore, err := rstore.New(rstore.Config{Client: rClient})
	if err != nil {
		mr.Close()
		_ = rClient.Close()
		t.Fatalf("failed to create redis store: %v", err)
	}

	secondaryStore := store.NewMemory()

	var errorCallbackCount atomic.Int64
	fallbackStore, err := store.NewFallback(store.FallbackConfig{
		Primary:          primaryStore,
		Secondary:        secondaryStore,
		FailureThreshold: 1,
		SuccessThreshold: 1,
		Cooldown:         60 * time.Millisecond,
		OnPrimaryError: func(_ context.Context, err error) {
			errorCallbackCount.Add(1)
		},
	})
	if err != nil {
		mr.Close()
		t.Fatalf("failed to create fallback store: %v", err)
	}
	defer func() { _ = fallbackStore.Close() }()

	limiter, err := algorithms.NewFixedWindow(algorithms.FixedWindowConfig{
		Limit:  5,
		Window: time.Minute,
		Store:  fallbackStore,
	})
	if err != nil {
		mr.Close()
		t.Fatalf("failed to create limiter: %v", err)
	}

	ctx := context.Background()

	// 1. Initial 2 requests while Redis is alive
	for i := 0; i < 2; i++ {
		res, err := limiter.Allow(ctx, "chaos_user")
		if err != nil || !res.Allowed {
			mr.Close()
			t.Fatalf("request %d failed on primary: %v", i+1, err)
		}
	}

	// 2. CHAOS EVENT: Shut down Redis!
	mr.Close()

	// 3. Requests should seamlessly fallback to memory store and trip the breaker open.
	for i := 0; i < 2; i++ {
		res, err := limiter.Allow(ctx, "chaos_user")
		if err != nil {
			t.Fatalf("request %d failed during Redis outage: %v", i+3, err)
		}
		if !res.Allowed {
			t.Fatalf("expected request %d to be allowed under fallback memory store", i+3)
		}
	}

	if errorCallbackCount.Load() == 0 {
		t.Errorf("Expected OnPrimaryError callback to be triggered during chaos event")
	}
	if fallbackStore.BreakerState() != store.CircuitOpen {
		t.Fatalf("expected breaker OPEN after Redis outage, got %v", fallbackStore.BreakerState())
	}

	// 4. RECOVERY: Restart miniredis on the same address and wait for half-open cooldown.
	mr2 := miniredis.NewMiniRedis()
	if err := mr2.StartAddr(addr); err != nil {
		t.Fatalf("failed to restart miniredis on %s: %v", addr, err)
	}
	defer mr2.Close()

	time.Sleep(80 * time.Millisecond)

	res, err := limiter.Allow(ctx, "chaos_user")
	if err != nil || !res.Allowed {
		t.Fatalf("expected recovery probe to succeed, got res=%+v err=%v", res, err)
	}
	if fallbackStore.BreakerState() != store.CircuitClosed {
		t.Fatalf("expected breaker CLOSED after recovery probe, got %v", fallbackStore.BreakerState())
	}
}
