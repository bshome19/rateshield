package chi_test

import (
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
	if extracted != "123" {
		t.Errorf("expected Chi route param 123 (ignoring query 999), got %q", extracted)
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
