package chi_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield/algorithms"
	"github.com/bshome19/rateshield/middleware"
	rchi "github.com/bshome19/rateshield/middleware/chi"
	"github.com/bshome19/rateshield/store"
	chiv5 "github.com/go-chi/chi/v5"
)

func TestChiMiddleware(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := algorithms.NewFixedWindow(algorithms.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	r := chiv5.NewRouter()
	r.Use(rchi.ChiSimple(limiter))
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

func TestChiKeyExtractorsAndOptions(t *testing.T) {
	paramExtractor := rchi.ChiKeyByURLParam("user_id")
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/users/123?user_id=123", nil)
	if got := paramExtractor(req); got != "123" {
		t.Errorf("expected param 123, got %q", got)
	}

	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()
	limiter, _ := algorithms.NewFixedWindow(algorithms.FixedWindowConfig{
		Limit:  10,
		Window: time.Minute,
		Store:  memStore,
	})

	r := chiv5.NewRouter()
	r.Use(rchi.ChiRateLimit(limiter,
		rchi.WithChiKeyExtractor(func(r *http.Request) string { return "test-ip" }),
		rchi.WithChiErrorHandler(middleware.DefaultErrorHandler),
		rchi.WithChiSkip(func(r *http.Request) bool { return r.URL.Path == "/health" }),
	))
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	hReq := httptest.NewRequestWithContext(t.Context(), "GET", "/health", nil)
	r.ServeHTTP(rec, hReq)
	if rec.Code != http.StatusOK {
		t.Errorf("Chi skip failed")
	}
}
