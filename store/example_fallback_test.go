package store_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	"github.com/bshome19/rateshield/store"
)

// unreachable stands in for a Redis store whose server is down.
type unreachable struct{ store.Store }

func (unreachable) AllowFixedWindow(context.Context, store.WindowRequest) (store.EvalResult, error) {
	return store.EvalResult{}, errors.New("connection refused")
}

func (unreachable) AllowSlidingWindowCounter(context.Context, store.WindowRequest) (store.EvalResult, error) {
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

// Choose per endpoint what happens while the primary store is down: login is blocked, and the public
// API keeps limiting from memory. Both share one store and one circuit breaker.
func ExampleFallbackStore_PrimaryOnly() {
	resilient, err := store.NewFallback(store.FallbackConfig{
		Primary:             unreachable{store.NewMemory()},
		FallbackScaleFactor: 0.25, // 4 servers, so each allows a quarter of the limit
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = resilient.Close() }()

	newLimiter := func(name string, limit int64, s store.Store) rateshield.Limiter {
		limiter, err := rateshield.New(
			rateshield.WithName(name),
			rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
			rateshield.WithLimit(limit),
			rateshield.WithWindow(time.Minute),
			rateshield.WithStore(s),
		)
		if err != nil {
			log.Fatal(err)
		}
		return limiter
	}

	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	mux := http.NewServeMux()
	mux.Handle("/login", middleware.Stdlib(middleware.Config{
		Limiter:      newLimiter("login", 5, resilient.PrimaryOnly()),
		FailStrategy: rateshield.FailClosed,
	})(page))
	mux.Handle("/", middleware.StdlibSimple(newLimiter("public", 100, resilient))(page))

	for _, path := range []string{"/login", "/"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
		fmt.Println(path, w.Code)
	}
	// Output:
	// /login 503
	// / 200
}
