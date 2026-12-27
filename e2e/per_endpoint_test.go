package e2e

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	"github.com/bshome19/rateshield/store"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

// TestE2E_PerEndpointPolicyWhenRedisHangs checks that login fails closed while the public API keeps
// limiting from memory, and that once the breaker is open neither waits for Redis.
func TestE2E_PerEndpointPolicyWhenRedisHangs(t *testing.T) {
	// A server that accepts connections and never answers.
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, conn) }()
		}
	}()

	const timeout = 200 * time.Millisecond
	redisStore, err := rstore.New(rstore.Config{Client: redis.NewClient(&redis.Options{
		Addr:          ln.Addr().String(),
		DialTimeout:   timeout,
		ReadTimeout:   timeout,
		WriteTimeout:  timeout,
		DialerRetries: 1,
		MaxRetries:    -1,
	})})
	if err != nil {
		t.Fatal(err)
	}
	resilient, err := store.NewFallback(store.FallbackConfig{
		Primary:             redisStore,
		FallbackScaleFactor: 0.5,
		FailureThreshold:    2,
		Cooldown:            time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resilient.Close() })

	newLimiter := func(name string, limit int64, s store.Store) rateshield.Limiter {
		limiter, err := rateshield.New(
			rateshield.WithName(name),
			rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
			rateshield.WithLimit(limit),
			rateshield.WithWindow(time.Hour),
			rateshield.WithStore(s),
		)
		if err != nil {
			t.Fatal(err)
		}
		return limiter
	}
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	mux := http.NewServeMux()
	mux.Handle("/login", middleware.Stdlib(middleware.Config{
		Limiter:      newLimiter("login", 5, resilient.PrimaryOnly()),
		FailStrategy: rateshield.FailClosed,
	})(ok))
	mux.Handle("/", middleware.StdlibSimple(newLimiter("public", 20, resilient))(ok))

	send := func(path string, n int) (codes map[int]int, elapsed time.Duration) {
		codes = make(map[int]int)
		start := time.Now()
		for range n {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
			codes[w.Code]++
		}
		return codes, time.Since(start)
	}

	// Two public requests time out and open the breaker, which login shares.
	if codes, _ := send("/", 2); codes[http.StatusOK] != 2 {
		t.Fatalf("public before the breaker opened: %v, want 2 allowed", codes)
	}
	if got := resilient.BreakerState(); got != store.CircuitOpen {
		t.Fatalf("breaker = %v, want OPEN", got)
	}

	codes, elapsed := send("/login", 30)
	if codes[http.StatusServiceUnavailable] != 30 {
		t.Errorf("login: %v, want 30 blocked with 503", codes)
	}
	if elapsed >= timeout {
		t.Errorf("30 logins took %v; with the breaker open none should wait for Redis", elapsed)
	}

	// Half of the limit of 20, less the 2 requests above.
	codes, elapsed = send("/", 30)
	if codes[http.StatusOK] != 8 || codes[http.StatusTooManyRequests] != 22 {
		t.Errorf("public: %v, want 8 allowed and 22 denied", codes)
	}
	if elapsed >= timeout {
		t.Errorf("30 public requests took %v; with the breaker open none should wait for Redis", elapsed)
	}
}
