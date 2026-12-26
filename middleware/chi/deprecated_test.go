package chi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rchi "github.com/bshome19/rateshield/middleware/chi"
	chiv5 "github.com/go-chi/chi/v5"
)

//nolint:staticcheck // the old names must keep working until v1.0.0
func TestDeprecatedNames(t *testing.T) {
	limiter := func() rateshield.Limiter {
		lim, err := rateshield.New(rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
			rateshield.WithLimit(1), rateshield.WithWindow(24*time.Hour))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		t.Cleanup(func() { _ = lim.Close() })
		return lim
	}
	var denied *rateshield.Result
	onDenied := func(w http.ResponseWriter, _ *http.Request, result *rateshield.Result) {
		denied = result
		w.WriteHeader(http.StatusTeapot)
	}
	tests := []struct {
		name       string
		mw         func(http.Handler) http.Handler
		wantDenied int
	}{
		{"Chi", rchi.Chi(rchi.ChiConfig{Limiter: limiter(), KeyExtractor: rchi.ChiKeyByURLParam("id")}), http.StatusTooManyRequests},
		{"ChiSimple", rchi.ChiSimple(limiter()), http.StatusTooManyRequests},
		{"WithChiErrorHandler", rchi.ChiRateLimit(limiter(), rchi.WithChiErrorHandler(onDenied)), http.StatusTeapot},
		{"WithChiErrorHandler(nil)", rchi.ChiRateLimit(limiter(), rchi.WithChiErrorHandler(nil)), http.StatusTooManyRequests},
	}
	for _, tt := range tests {
		r := chiv5.NewRouter()
		r.With(tt.mw).Get("/users/{id}", func(http.ResponseWriter, *http.Request) {})
		for i, want := range []int{http.StatusOK, tt.wantDenied} {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/users/1", nil))
			if rec.Code != want {
				t.Errorf("%s request %d: status %d, want %d", tt.name, i+1, rec.Code, want)
			}
		}
	}
	if denied == nil || denied.Limit != 1 {
		t.Errorf("WithChiErrorHandler got result %+v, want limit 1", denied)
	}
}
