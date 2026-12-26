package gin_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rgin "github.com/bshome19/rateshield/middleware/gin"
	gingonic "github.com/gin-gonic/gin"
)

var errStoreDown = errors.New("store down")

type brokenLimiter struct{ rateshield.Limiter }

func (brokenLimiter) Allow(context.Context, string) (rateshield.Result, error) {
	return rateshield.Result{}, errStoreDown
}

func serve(t *testing.T, cfg rgin.Config, path string) (status int, header http.Header, served bool) {
	t.Helper()
	gingonic.SetMode(gingonic.TestMode)
	r := gingonic.New()
	r.Use(rgin.New(cfg))
	r.GET("/users/:id", func(*gingonic.Context) { served = true })
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec.Code, rec.Header(), served
}

func TestStoreErrorHandling(t *testing.T) {
	var got error
	custom := func(c *gingonic.Context, err error) {
		got = err
		c.Status(http.StatusTeapot)
	}
	tests := []struct {
		name       string
		cfg        rgin.Config
		wantStatus int
		wantServed bool
		wantErr    error
	}{
		{"fail open by default", rgin.Config{}, http.StatusOK, true, nil},
		{"fail closed", rgin.Config{FailStrategy: rateshield.FailClosed}, http.StatusServiceUnavailable, false, nil},
		{"custom handler", rgin.Config{FailStrategy: rateshield.FailClosed, StoreErrorHandler: custom}, http.StatusTeapot, false, errStoreDown},
	}
	for _, tt := range tests {
		got = nil
		tt.cfg.Limiter = brokenLimiter{}
		status, _, served := serve(t, tt.cfg, "/users/1")
		if status != tt.wantStatus || served != tt.wantServed || !errors.Is(got, tt.wantErr) {
			t.Errorf("%s: status=%d served=%v err=%v, want %d, %v, %v", tt.name, status, served, got, tt.wantStatus, tt.wantServed, tt.wantErr)
		}
	}

	// FailOpen would never call the handler, so that combination is a mistake.
	defer func() {
		if recover() == nil {
			t.Error("StoreErrorHandler without FailClosed was accepted")
		}
	}()
	rgin.New(rgin.Config{Limiter: brokenLimiter{}, StoreErrorHandler: custom})
}

type fixedLimiter struct {
	rateshield.Limiter
	res rateshield.Result
}

func (l fixedLimiter) Allow(context.Context, string) (rateshield.Result, error) {
	return l.res, nil
}

func TestDeniedHandler(t *testing.T) {
	denied := rateshield.Result{Limit: 7, RetryAfter: 1500 * time.Millisecond, ResetAt: time.Now().Add(time.Minute)}
	var got rateshield.Result
	cfg := rgin.Config{
		Limiter: fixedLimiter{res: denied},
		DeniedHandler: func(c *gingonic.Context, result rateshield.Result) {
			got = result
			c.Status(http.StatusTeapot)
		},
	}
	status, header, served := serve(t, cfg, "/users/1")
	if status != http.StatusTeapot || served || got != denied {
		t.Errorf("status=%d served=%v result=%+v, want 418 with %+v", status, served, got, denied)
	}
	if header.Get("Retry-After") != "2" || header.Get("X-RateLimit-Limit") != "7" {
		t.Errorf("headers = %v, want Retry-After 2 and X-RateLimit-Limit 7", header)
	}

	cfg.DeniedHandler = nil
	if status, _, served := serve(t, cfg, "/users/1"); status != http.StatusTooManyRequests || served {
		t.Errorf("default: status=%d served=%v, want 429", status, served)
	}
}

func TestKeyExtractor_ReadsRouteParams(t *testing.T) {
	cfg := rgin.Config{
		Limiter:      newLimiter(t, 1),
		KeyExtractor: func(c *gingonic.Context) string { return c.FullPath() + ":" + c.Param("id") },
	}
	for _, step := range []struct {
		path string
		want int
	}{{"/users/1", 200}, {"/users/1", 429}, {"/users/2", 200}} {
		if status, _, _ := serve(t, cfg, step.path); status != step.want {
			t.Errorf("%s: status %d, want %d", step.path, status, step.want)
		}
	}
}

//nolint:staticcheck // the old names must keep working until v1.0.0
func TestDeprecatedNames(t *testing.T) {
	for _, mw := range []gingonic.HandlerFunc{rgin.Gin(rgin.GinConfig{Limiter: newLimiter(t, 1)}), rgin.GinSimple(newLimiter(t, 1))} {
		r := gingonic.New()
		r.GET("/", mw, func(*gingonic.Context) {})
		for i, want := range []int{200, 429} {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
			if rec.Code != want {
				t.Errorf("request %d: status %d, want %d", i+1, rec.Code, want)
			}
		}
	}
}
