package redis_test

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

// Share one limit between every server that uses the same Redis.
func ExampleNew() {
	redisStore, err := rstore.New(rstore.Config{
		Client: redis.NewClient(&redis.Options{Addr: "localhost:6379"}),
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = redisStore.Close() }() // also closes the client

	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
		rateshield.WithLimit(100),
		rateshield.WithWindow(time.Minute),
		rateshield.WithStore(redisStore),
	)
	if err != nil {
		log.Fatal(err)
	}

	res, err := limiter.Allow(context.Background(), "user-123")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Allowed, res.Remaining)
}

// Keep limiting from memory while Redis is down.
func ExampleNew_failover() {
	redisStore, err := rstore.New(rstore.Config{
		Client: redis.NewClient(&redis.Options{
			Addr: "localhost:6379",
			// Fail fast: until the circuit breaker opens, requests wait for these.
			DialTimeout:   200 * time.Millisecond,
			ReadTimeout:   200 * time.Millisecond,
			WriteTimeout:  200 * time.Millisecond,
			DialerRetries: 1,  // one attempt; the default is 5
			MaxRetries:    -1, // no retries; 0 means the default of 3
		}),
	})
	if err != nil {
		log.Fatal(err)
	}

	resilient, err := store.NewFallback(store.FallbackConfig{
		Primary:             redisStore,
		FallbackScaleFactor: 0.25, // 4 servers, so each allows a quarter of the limit
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = resilient.Close() }() // also closes redisStore

	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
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
	fmt.Println(res.Allowed, res.Limit)
}
