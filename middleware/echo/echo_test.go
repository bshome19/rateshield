package echo_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield/algorithms"
	recho "github.com/bshome19/rateshield/middleware/echo"
	"github.com/bshome19/rateshield/store"
	labstackecho "github.com/labstack/echo/v4"
)

func TestEchoMiddleware(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := algorithms.NewFixedWindow(algorithms.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	e := labstackecho.New()
	e.Use(recho.EchoSimple(limiter))
	e.GET("/test", func(c labstackecho.Context) error {
		return c.String(http.StatusOK, "OK")
	})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
		req.RemoteAddr = "10.0.0.3:1234"
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Echo: expected 200, got %d", rec.Code)
		}
	}

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
	req.RemoteAddr = "10.0.0.3:1234"
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("Echo: expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Errorf("Echo: expected Retry-After header on 429")
	}

	cE := e.NewContext(req, httptest.NewRecorder())
	_ = recho.EchoKeyByIP()(cE)
	_ = recho.EchoKeyByHeader("X-API-Key")(cE)
	_ = recho.EchoKeyByPath()(cE)
	_ = recho.EchoKeyByIPAndPath()(cE)
	_ = recho.EchoKeyByUserID("user_id")(cE)
	_ = recho.EchoKeyByParam("id")(cE)
}
