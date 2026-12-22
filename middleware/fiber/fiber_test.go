package fiber_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield/algorithms"
	rfiber "github.com/bshome19/rateshield/middleware/fiber"
	"github.com/bshome19/rateshield/store"
	gofiber "github.com/gofiber/fiber/v2"
)

func TestFiberMiddleware(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := algorithms.NewFixedWindow(algorithms.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	app := gofiber.New()
	app.Use(rfiber.FiberSimple(limiter))
	app.Get("/test", func(c *gofiber.Ctx) error {
		return c.SendString("OK")
	})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
		req.RemoteAddr = "10.0.0.2:1234"
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("Fiber test error: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("Fiber: expected 200, got %d", resp.StatusCode)
		}
	}

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("Fiber throttled error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("Fiber: expected 429, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Errorf("Fiber: expected Retry-After header")
	}
}
