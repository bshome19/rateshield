package middleware

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
)

// Clients that disconnect before the limit is checked must not reach the handler uncounted.
func TestStdlib_DisconnectedClientsDoNotBypassTheLimit(t *testing.T) {
	fallback, err := store.NewFallback(store.FallbackConfig{Primary: store.NewMemory()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fallback.Close() })
	memory := store.NewMemory()
	t.Cleanup(func() { _ = memory.Close() })

	for name, s := range map[string]store.Store{"memory": memory, "fallback": fallback} {
		for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
			t.Run(name+" "+proto, func(t *testing.T) {
				const limit = 3
				limiter, err := rateshield.New(
					rateshield.WithName(proto[5:]),
					rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
					rateshield.WithLimit(limit),
					rateshield.WithWindow(24*time.Hour),
					rateshield.WithStore(s),
				)
				if err != nil {
					t.Fatal(err)
				}

				var served atomic.Int64
				limited := StdlibSimple(limiter)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) }))
				arrived, finished := make(chan string), make(chan struct{})
				srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/disconnect" {
						arrived <- r.Proto
						<-r.Context().Done() // the server has noticed that the client is gone
						defer func() { finished <- struct{}{} }()
					}
					limited.ServeHTTP(w, r)
				}))
				protocols := new(http.Protocols)
				protocols.SetHTTP1(proto == "HTTP/1.1")
				protocols.SetUnencryptedHTTP2(proto == "HTTP/2.0")
				srv.Config.Protocols = protocols
				srv.Start()
				t.Cleanup(srv.Close)
				client := &http.Client{Transport: &http.Transport{Protocols: protocols}}
				t.Cleanup(client.CloseIdleConnections)

				get := func(ctx context.Context, path string) (int, error) {
					req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
					if err != nil {
						return 0, err
					}
					resp, err := client.Do(req)
					if err != nil {
						return 0, err
					}
					return resp.StatusCode, resp.Body.Close()
				}

				for range 4 * limit {
					ctx, disconnect := context.WithCancel(t.Context())
					done := make(chan struct{})
					go func() {
						defer close(done)
						_, _ = get(ctx, "/disconnect") // fails, because it is canceled
					}()
					if got := <-arrived; got != proto {
						t.Errorf("request used %s, want %s", got, proto)
					}
					disconnect()
					<-finished
					<-done
				}
				if n := served.Load(); n != 0 {
					t.Errorf("handler ran for %d of %d disconnected clients, want 0", n, 4*limit)
				}

				// Clients that stay connected still get the full limit.
				for i := range limit + 1 {
					want := http.StatusOK
					if i == limit {
						want = http.StatusTooManyRequests
					}
					if status, err := get(t.Context(), "/"); err != nil || status != want {
						t.Errorf("request %d: status=%d err=%v, want %d", i+1, status, err, want)
					}
				}
			})
		}
	}
}

// contextErrorLimiter fails like a store with its own timeout, whatever the request's context.
type contextErrorLimiter struct{ rateshield.Limiter }

func (contextErrorLimiter) Allow(context.Context, string) (rateshield.Result, error) {
	return rateshield.Result{}, &net.OpError{Op: "read", Err: context.DeadlineExceeded}
}

func TestStdlib_DoneContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()

	tests := []struct {
		name       string
		ctx        context.Context
		limiter    rateshield.Limiter
		strategy   rateshield.FailStrategy
		wantStatus int
		wantServed bool
	}{
		{"canceled", canceled, brokenLimiter{}, rateshield.FailOpen, 499, false},
		{"deadline exceeded", expired, brokenLimiter{}, rateshield.FailOpen, http.StatusServiceUnavailable, false},
		{"canceled, fail closed", canceled, brokenLimiter{}, rateshield.FailClosed, http.StatusServiceUnavailable, false},
		{"only the store timed out", context.Background(), contextErrorLimiter{}, rateshield.FailOpen, http.StatusOK, true},
		{"canceled after being allowed", canceled, fixedLimiter{res: rateshield.Result{Allowed: true}}, rateshield.FailOpen, http.StatusOK, true},
	}
	for _, tt := range tests {
		served := false
		h := Stdlib(Config{Limiter: tt.limiter, FailStrategy: tt.strategy})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(tt.ctx, http.MethodGet, "/", nil))
		if rec.Code != tt.wantStatus || served != tt.wantServed {
			t.Errorf("%s: status=%d served=%v, want %d and %v", tt.name, rec.Code, served, tt.wantStatus, tt.wantServed)
		}
	}
}
