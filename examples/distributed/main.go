// Command distributed limits requests through Redis and keeps limiting from memory while Redis is
// down. README.md in this directory shows how to try it.
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	"github.com/bshome19/rateshield/store"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

// servers is how many copies of this program share the limit.
const servers = 2

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	redisStore, err := rstore.New(rstore.Config{
		Client: redis.NewClient(&redis.Options{
			Addr: env("REDIS_ADDR", "localhost:6379"),
			// Fail fast: until the circuit breaker opens, requests wait for these.
			DialTimeout:   200 * time.Millisecond,
			ReadTimeout:   200 * time.Millisecond,
			WriteTimeout:  200 * time.Millisecond,
			DialerRetries: 1,  // one attempt; the default is 5
			MaxRetries:    -1, // no retries; 0 means the default of 3
		}),
		Prefix: "rateshield:demo:",
	})
	if err != nil {
		return fmt.Errorf("create Redis store: %w", err)
	}

	resilient, err := store.NewFallback(store.FallbackConfig{
		Primary: redisStore,
		Secondary: store.NewMemoryWithConfig(store.MemoryConfig{
			MaxEntries: 100_000, // bounds memory use
		}),
		FallbackScaleFactor: 1.0 / servers, // together, the servers still allow the full limit
	})
	if err != nil {
		_ = redisStore.Close()
		return fmt.Errorf("create fallback store: %w", err)
	}
	defer func() { _ = resilient.Close() }() // also closes both stores
	go logStateChanges(resilient)

	// Each client IP gets 20 requests per 10 seconds, counted across all servers.
	public, err := rateshield.New(
		rateshield.WithName("public"),
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
		rateshield.WithLimit(20),
		rateshield.WithWindow(10*time.Second),
		rateshield.WithStore(resilient),
	)
	if err != nil {
		return fmt.Errorf("create public limiter: %w", err)
	}

	// Login is stricter, and is blocked while Redis is down instead of being limited from memory.
	login, err := rateshield.New(
		rateshield.WithName("login"),
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
		rateshield.WithLimit(5),
		rateshield.WithWindow(10*time.Second),
		rateshield.WithStore(resilient.PrimaryOnly()),
	)
	if err != nil {
		return fmt.Errorf("create login limiter: %w", err)
	}

	hello := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintln(w, "hello")
	})
	mux := http.NewServeMux()
	mux.Handle("/", middleware.StdlibSimple(public)(hello))
	mux.Handle("/login", middleware.Stdlib(middleware.Config{
		Limiter:      login,
		FailStrategy: rateshield.FailClosed,
	})(hello))

	addr := "localhost:" + env("PORT", "8081")
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("listening on http://%s", addr)
	return srv.ListenAndServe()
}

// logStateChanges reports when the circuit breaker switches between Redis and memory.
func logStateChanges(fs *store.FallbackStore) {
	last := store.CircuitClosed
	for range time.Tick(50 * time.Millisecond) {
		state := fs.BreakerState()
		if state == last {
			continue
		}
		last = state
		switch state {
		case store.CircuitClosed:
			log.Print("Redis is back: sharing limits again")
		case store.CircuitOpen:
			log.Print("Redis is down: limiting from memory, blocking logins")
		case store.CircuitHalfOpen:
			log.Print("trying Redis again")
		}
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
