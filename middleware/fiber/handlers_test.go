package fiber_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rfiber "github.com/bshome19/rateshield/middleware/fiber"
	gofiber "github.com/gofiber/fiber/v2"
)

var errStoreDown = errors.New("store down")

type brokenLimiter struct{ rateshield.Limiter }

func (brokenLimiter) Allow(context.Context, string) (rateshield.Result, error) {
	return rateshield.Result{}, errStoreDown
}

func serve(t *testing.T, cfg rfiber.Config, path string) (status int, header http.Header, served bool) {
	t.Helper()
	app := gofiber.New()
	app.Use(rfiber.New(cfg))
	app.Get("/users/:id", func(*gofiber.Ctx) error { served = true; return nil })
	resp, err := app.Test(httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header, served
}

func TestStoreErrorHandling(t *testing.T) {
	var got error
	custom := func(c *gofiber.Ctx, err error) error {
		got = err
		return c.SendStatus(http.StatusTeapot)
	}
	tests := []struct {
		name       string
		cfg        rfiber.Config
		wantStatus int
		wantServed bool
		wantErr    error
	}{
		{"fail open by default", rfiber.Config{}, http.StatusOK, true, nil},
		{"fail closed", rfiber.Config{FailStrategy: rateshield.FailClosed}, http.StatusServiceUnavailable, false, nil},
		{"custom handler", rfiber.Config{FailStrategy: rateshield.FailClosed, StoreErrorHandler: custom}, http.StatusTeapot, false, errStoreDown},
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
	rfiber.New(rfiber.Config{Limiter: brokenLimiter{}, StoreErrorHandler: custom})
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
	cfg := rfiber.Config{
		Limiter: fixedLimiter{res: denied},
		DeniedHandler: func(c *gofiber.Ctx, result rateshield.Result) error {
			got = result
			return c.SendStatus(http.StatusTeapot)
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
		old, now func(*gofiber.Ctx) string
		want     string
	}{
		{"FiberKeyByIP", rfiber.FiberKeyByIP(), rfiber.KeyByIP(), "0.0.0.0"},
		{"FiberKeyByHeader", rfiber.FiberKeyByHeader("X-User"), rfiber.KeyByHeader("X-User"), "ann"},
		{"FiberKeyByUserID", rfiber.FiberKeyByUserID("X-User"), rfiber.KeyByUserID("X-User"), "user:ann"},
		{"FiberKeyByRoute", rfiber.FiberKeyByRoute(), rfiber.KeyByPath(), "GET:/users/1"},
		{"FiberKeyByIPAndRoute", rfiber.FiberKeyByIPAndRoute(), rfiber.KeyByIPAndPath(), "0.0.0.0:GET:/users/1"},
	}
	app := gofiber.New()
	app.Use(rfiber.Fiber(rfiber.FiberConfig{Limiter: newLimiter(t, 1)}))
	app.Get("/users/:id", rfiber.FiberSimple(newLimiter(t, 1)), func(c *gofiber.Ctx) error {
		for _, tt := range tests {
			if old, now := tt.old(c), tt.now(c); old != tt.want || now != tt.want {
				t.Errorf("%s = %q, replacement = %q, want %q", tt.name, old, now, tt.want)
			}
		}
		return nil
	})
	for i, want := range []int{200, 429} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/users/1", nil)
		req.Header.Set("X-User", "ann")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("request %d: status %d, want %d", i+1, resp.StatusCode, want)
		}
	}
}
