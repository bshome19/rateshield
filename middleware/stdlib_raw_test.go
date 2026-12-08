package middleware

import (
	"context"
	"testing"

	"github.com/bshome19/rateshield/algorithms"
	"github.com/bshome19/rateshield/store"
)

// TestRawGo_WithoutFramework tests rateshield directly in plain Go code without any HTTP router.
func TestRawGo_WithoutFramework(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, err := algorithms.NewTokenBucket(algorithms.TokenBucketConfig{
		Rate:     5,
		Capacity: 3,
		Store:    memStore,
	})
	if err != nil {
		t.Fatalf("failed to create limiter: %v", err)
	}

	ctx := context.Background()
	key := "user_raw_go_123"

	for i := 0; i < 3; i++ {
		res, err := limiter.Allow(ctx, key)
		if err != nil {
			t.Fatalf("unexpected error on request %d: %v", i+1, err)
		}
		if !res.Allowed {
			t.Fatalf("expected request %d to be allowed", i+1)
		}
	}

	res, err := limiter.Allow(ctx, key)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Allowed {
		t.Fatalf("expected 4th request to be blocked")
	}
}
