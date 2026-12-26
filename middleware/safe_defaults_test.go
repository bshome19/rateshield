package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bshome19/rateshield"
)

func TestStdlib_NilLimiterPanics(t *testing.T) {
	for name, build := range map[string]func(){
		"Stdlib":       func() { Stdlib(Config{}) },
		"StdlibSimple": func() { StdlibSimple(nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s accepted a nil Limiter", name)
				}
			}()
			build()
		}()
	}
}

// Leaving out the header a limit is keyed by must not lift the limit.
func TestStdlib_EmptyKeyFallsBackToClientIP(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 2)
	defer func() { _ = memStore.Close() }()
	h := Stdlib(Config{Limiter: limiter, KeyExtractor: rateshield.KeyByHeader("X-API-Key")})(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	send := func(remoteAddr string) int {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = remoteAddr
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr.Code
	}
	for i, want := range []int{200, 200, 429} {
		if got := send("192.0.2.1:1000"); got != want {
			t.Errorf("request %d: status %d, want %d", i+1, got, want)
		}
	}
	if got := send("192.0.2.2:1000"); got != 200 {
		t.Errorf("another client: status %d, want 200", got)
	}
}
