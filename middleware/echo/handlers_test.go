package echo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	recho "github.com/bshome19/rateshield/middleware/echo"
	labstackecho "github.com/labstack/echo/v4"
)

var errStoreDown = errors.New("store down")

type brokenLimiter struct{ rateshield.Limiter }

func (brokenLimiter) Allow(context.Context, string) (rateshield.Result, error) {
	return rateshield.Result{}, errStoreDown
}

func serve(t *testing.T, cfg recho.Config, path string) (status int, header http.Header, served bool) {
	t.Helper()
	e := labstackecho.New()
	e.Use(recho.New(cfg))
	e.GET("/users/:id", func(c labstackecho.Context) error { served = true; return c.NoContent(http.StatusOK) })
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec.Code, rec.Header(), served
}

func TestStoreErrorHandling(t *testing.T) {
	var got error
	custom := func(c labstackecho.Context, err error) error {
		got = err
		return c.NoContent(http.StatusTeapot)
	}
	tests := []struct {
		name       string
		cfg        recho.Config
		wantStatus int
		wantServed bool
		wantErr    error
	}{
		{"fail open by default", recho.Config{}, http.StatusOK, true, nil},
		{"fail closed", recho.Config{FailStrategy: rateshield.FailClosed}, http.StatusServiceUnavailable, false, nil},
		{"custom handler", recho.Config{FailStrategy: rateshield.FailClosed, StoreErrorHandler: custom}, http.StatusTeapot, false, errStoreDown},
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
	recho.New(recho.Config{Limiter: brokenLimiter{}, StoreErrorHandler: custom})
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
	cfg := recho.Config{
		Limiter: fixedLimiter{res: denied},
		DeniedHandler: func(c labstackecho.Context, result rateshield.Result) error {
			got = result
			return c.NoContent(http.StatusTeapot)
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

//nolint:staticcheck // the old names must keep working until v1.0.0
func TestDeprecatedNames(t *testing.T) {
	tests := []struct {
		name     string
		old, now func(labstackecho.Context) string
		want     string
	}{
		{"EchoKeyByIP", recho.EchoKeyByIP(), recho.KeyByIP(), "192.0.2.1"},
		{"EchoKeyByHeader", recho.EchoKeyByHeader("X-User"), recho.KeyByHeader("X-User"), "ann"},
		{"EchoKeyByUserID", recho.EchoKeyByUserID("X-User"), recho.KeyByUserID("X-User"), "user:ann"},
		{"EchoKeyByPath", recho.EchoKeyByPath(), recho.KeyByRoute(), "GET:/users/:id"},
		{"EchoKeyByIPAndPath", recho.EchoKeyByIPAndPath(), recho.KeyByIPAndRoute(), "192.0.2.1:GET:/users/:id"},
		{"EchoKeyByParam", recho.EchoKeyByParam("id"), recho.KeyByParam("id"), "1"},
	}
	e := labstackecho.New()
	e.Use(recho.Echo(recho.EchoConfig{Limiter: newLimiter(t, 1)}))
	e.GET("/users/:id", func(c labstackecho.Context) error {
		for _, tt := range tests {
			if old, now := tt.old(c), tt.now(c); old != tt.want || now != tt.want {
				t.Errorf("%s = %q, replacement = %q, want %q", tt.name, old, now, tt.want)
			}
		}
		return c.NoContent(http.StatusOK)
	}, recho.EchoSimple(newLimiter(t, 1)))
	for i, want := range []int{200, 429} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/users/1", nil)
		req.Header.Set("X-User", "ann")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("request %d: status %d, want %d", i+1, rec.Code, want)
		}
	}
}
