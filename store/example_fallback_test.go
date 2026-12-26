package store_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
)

// unreachable stands in for a Redis store whose server is down.
type unreachable struct{ store.Store }

func (unreachable) AllowFixedWindow(context.Context, store.WindowRequest) (store.EvalResult, error) {
	return store.EvalResult{}, errors.New("connection refused")
}

// Keep limiting from memory while the primary store is down. In an application, Primary is the
// store from github.com/bshome19/rateshield/store/redis.
func ExampleNewFallback() {
	resilient, err := store.NewFallback(store.FallbackConfig{
		Primary:             unreachable{store.NewMemory()},
		FallbackScaleFactor: 0.25, // 4 servers, so each allows a quarter of the limit
		OnPrimaryError: func(ctx context.Context, err error) {
			fmt.Println("primary failed:", err)
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = resilient.Close() }() // also closes both stores

	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
		rateshield.WithLimit(100),
		rateshield.WithWindow(time.Minute),
		rateshield.WithStore(resilient),
	)
	if err != nil {
		log.Fatal(err)
	}

	res, err := limiter.Allow(context.Background(), "user-123")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("allowed=%t limit=%d\n", res.Allowed, res.Limit)
	// Output:
	// primary failed: connection refused
	// allowed=true limit=25
}
