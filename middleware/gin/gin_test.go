package gin_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rgin "github.com/bshome19/rateshield/middleware/gin"
	"github.com/bshome19/rateshield/store"
	gingonic "github.com/gin-gonic/gin"
)

func TestGinMiddleware(t *testing.T) {
	gingonic.SetMode(gingonic.TestMode)

	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := rateshield.NewFixedWindow(rateshield.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	r := gingonic.New()
	r.Use(rgin.NewSimple(limiter))
	r.GET("/test", func(c *gingonic.Context) {
		c.String(http.StatusOK, "OK")
	})

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("Gin: expected 200, got %d", w.Code)
		}
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("Gin: expected 429, got %d", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Errorf("Gin: expected Retry-After header on 429")
	}
}
