package echo_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	recho "github.com/bshome19/rateshield/middleware/echo"
	labstackecho "github.com/labstack/echo/v4"
)

func TestEcho_NilLimiterPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a nil Limiter was accepted")
		}
	}()
	recho.EchoSimple(nil)
}

func newLimiter(t *testing.T, limit int64) rateshield.Limiter {
	t.Helper()
	lim, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
		rateshield.WithLimit(limit),
		rateshield.WithWindow(24*time.Hour),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = lim.Close() })
	return lim
}

// Leaving out the header a limit is keyed by must not lift the limit.
func TestEcho_EmptyKeyFallsBackToClientIP(t *testing.T) {
	e := labstackecho.New()
	e.Use(recho.Echo(recho.EchoConfig{Limiter: newLimiter(t, 1), KeyExtractor: recho.EchoKeyByHeader("X-API-Key")}))
	e.GET("/", func(c labstackecho.Context) error { return c.NoContent(http.StatusOK) })
	for i, want := range []int{200, 429} {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		if w.Code != want {
			t.Errorf("request %d: status %d, want %d", i+1, w.Code, want)
		}
	}
}
