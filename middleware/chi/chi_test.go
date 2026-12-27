package chi_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	rchi "github.com/bshome19/rateshield/middleware/chi"
	"github.com/bshome19/rateshield/store"
	chiv5 "github.com/go-chi/chi/v5"
)

func TestChiMiddleware(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := rateshield.NewFixedWindow(rateshield.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	r := chiv5.NewRouter()
	r.Use(rchi.NewSimple(limiter))
	r.Get("/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
		req.RemoteAddr = "10.0.0.4:1234"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Chi: expected 200, got %d", rec.Code)
		}
	}

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
	req.RemoteAddr = "10.0.0.4:1234"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("Chi: expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Errorf("Chi: expected Retry-After header")
	}
	body, _ := io.ReadAll(rec.Body)
	if len(body) == 0 {
		t.Fatalf("Chi: expected response body on 429")
	}
}

//nolint:staticcheck // covers the deprecated options
func TestChiKeyExtractorsAndOptions(t *testing.T) {
	paramExtractor := rchi.KeyByURLParam("user_id")
	// Query parameter fallback is disabled by default to prevent cache-busting bypasses.
	qReq := httptest.NewRequestWithContext(t.Context(), "GET", "/users?user_id=spoof", nil)
	if got := paramExtractor(qReq); got != "" {
		t.Errorf("expected empty key without Chi route param, got %q", got)
	}

	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()
	limiter, _ := rateshield.NewFixedWindow(rateshield.FixedWindowConfig{
		Limit:  10,
		Window: time.Minute,
		Store:  memStore,
	})

	var extracted string
	r := chiv5.NewRouter()
	r.Use(rchi.ChiRateLimit(limiter,
		rchi.WithChiKeyExtractor(func(r *http.Request) string { return "test-ip" }),
		rchi.WithChiErrorHandler(middleware.DefaultErrorHandler),
		rchi.WithChiFailStrategy(middleware.Config{}.FailStrategy),
		rchi.WithChiSkip(func(r *http.Request) bool { return r.URL.Path == "/health" }),
	))
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/users/{user_id}", func(w http.ResponseWriter, r *http.Request) {
		extracted = paramExtractor(r)
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	hReq := httptest.NewRequestWithContext(t.Context(), "GET", "/health", nil)
	r.ServeHTTP(rec, hReq)
	if rec.Code != http.StatusOK {
		t.Errorf("Chi skip failed")
	}

	uRec := httptest.NewRecorder()
	uReq := httptest.NewRequestWithContext(t.Context(), "GET", "/users/123?user_id=999", nil)
	r.ServeHTTP(uRec, uReq)
	if extracted != "param:123" {
		t.Errorf("expected param:123 (ignoring query 999), got %q", extracted)
	}
}

func TestChiKeyByURLParam_Placement(t *testing.T) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	tests := []struct {
		name  string
		route func(r chiv5.Router, mw func(http.Handler) http.Handler)
		// otherUser is the status for a second user from the same IP after the first spent the quota.
		otherUser int
	}{
		{"With", func(r chiv5.Router, mw func(http.Handler) http.Handler) {
			r.With(mw).Get("/users/{id}", ok)
		}, http.StatusOK},
		{"Group", func(r chiv5.Router, mw func(http.Handler) http.Handler) {
			r.Group(func(r chiv5.Router) { r.Use(mw); r.Get("/users/{id}", ok) })
		}, http.StatusOK},
		{"Use falls back to the client IP", func(r chiv5.Router, mw func(http.Handler) http.Handler) {
			r.Use(mw)
			r.Get("/users/{id}", ok)
		}, http.StatusTooManyRequests},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			memStore := store.NewMemory()
			defer func() { _ = memStore.Close() }()
			limiter, err := rateshield.NewFixedWindow(rateshield.FixedWindowConfig{Limit: 1, Window: 24 * time.Hour, Store: memStore})
			if err != nil {
				t.Fatalf("NewFixedWindow: %v", err)
			}
			r := chiv5.NewRouter()
			tt.route(r, rchi.New(rchi.Config{Limiter: limiter, KeyExtractor: rchi.KeyByURLParam("id")}))
			for _, step := range []struct {
				path string
				want int
			}{{"/users/1", http.StatusOK}, {"/users/1", http.StatusTooManyRequests}, {"/users/2", tt.otherUser}} {
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, step.path, nil))
				if rec.Code != step.want {
					t.Errorf("%s: status %d, want %d", step.path, rec.Code, step.want)
				}
			}
		})
	}
}

// Clients that disconnect before the limit is checked must not reach the handler uncounted.
func TestChi_DisconnectedClientsDoNotBypassTheLimit(t *testing.T) {
	const limit = 3
	served := 0
	finished := make(chan struct{})
	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
		rateshield.WithLimit(limit),
		rateshield.WithWindow(24*time.Hour),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()
	router := chiv5.NewRouter()
	router.Use(rchi.NewSimple(limiter))
	router.Get("/", func(http.ResponseWriter, *http.Request) { served++ })
	arrived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done() // the server has noticed that the client is gone
		router.ServeHTTP(w, r)
		finished <- struct{}{}
	}))
	defer srv.Close()

	for range 4 * limit {
		ctx, disconnect := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			if err != nil {
				return
			}
			if resp, err := srv.Client().Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}()
		<-arrived
		disconnect()
		<-finished
		<-done
	}
	if served != 0 {
		t.Errorf("handler ran for %d of %d disconnected clients, want 0", served, 4*limit)
	}

	// Clients that stay connected still get the full limit.
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:1234" // the same client IP as above
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("request %d: status=%d, want %d", i+1, rec.Code, want)
		}
	}
}

// A parameter must not match the key of a client that is limited by IP on a route without the parameter.
func TestKeyByURLParam_CannotUseUpAnIPsLimit(t *testing.T) {
	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
		rateshield.WithLimit(1),
		rateshield.WithWindow(24*time.Hour),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()
	limit := rchi.New(rchi.Config{Limiter: limiter, KeyExtractor: rchi.KeyByURLParam("id")})
	router := chiv5.NewRouter()
	router.With(limit).Get("/users/{id}", func(http.ResponseWriter, *http.Request) {})
	router.With(limit).Get("/login", func(http.ResponseWriter, *http.Request) {})
	for _, step := range []struct{ from, path string }{{"198.51.100.1", "/users/203.0.113.8"}, {"203.0.113.8", "/login"}} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, step.path, nil)
		req.RemoteAddr = step.from + ":1"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s from %s: status %d, want 200", step.path, step.from, rec.Code)
		}
	}
}
