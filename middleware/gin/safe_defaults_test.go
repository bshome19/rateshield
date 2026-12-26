package gin_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rgin "github.com/bshome19/rateshield/middleware/gin"
	gingonic "github.com/gin-gonic/gin"
)

func TestGin_NilLimiterPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a nil Limiter was accepted")
		}
	}()
	rgin.NewSimple(nil)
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
func TestGin_EmptyKeyFallsBackToClientIP(t *testing.T) {
	gingonic.SetMode(gingonic.TestMode)
	r := gingonic.New()
	r.Use(rgin.New(rgin.Config{Limiter: newLimiter(t, 1), KeyExtractor: rgin.KeyFromRequest(rateshield.KeyByHeader("X-API-Key"))}))
	r.GET("/", func(c *gingonic.Context) { c.Status(http.StatusOK) })
	for i, want := range []int{200, 429} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		if w.Code != want {
			t.Errorf("request %d: status %d, want %d", i+1, w.Code, want)
		}
	}
}
