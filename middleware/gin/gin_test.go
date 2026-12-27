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

func TestSkip_BypassesTheLimit(t *testing.T) {
	cfg := rgin.Config{Limiter: newLimiter(t, 1), Skip: func(c *gingonic.Context) bool { return c.Param("id") == "health" }}
	for _, step := range []struct {
		path string
		want int
	}{{"/users/1", 200}, {"/users/health", 200}, {"/users/health", 200}, {"/users/1", 429}} {
		if status, _, served := serve(t, cfg, step.path); status != step.want || served != (step.want == 200) {
			t.Errorf("%s: status=%d served=%v, want %d", step.path, status, served, step.want)
		}
	}
}

// Clients that disconnect before the limit is checked must not reach the handler uncounted.
func TestGin_DisconnectedClientsDoNotBypassTheLimit(t *testing.T) {
	const limit = 3
	served := 0
	finished := make(chan struct{})
	router := gingonic.New()
	router.Use(rgin.NewSimple(newLimiter(t, limit)))
	router.GET("/", func(*gingonic.Context) { served++ })
	arrived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done() // the server has noticed that the client is gone
		router.ServeHTTP(w, r)
		finished <- struct{}{}
	}))
	defer srv.Close()

	for range 4 * limit {
		ctx, disconnect := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			if err != nil {
				return
			}
			if resp, err := srv.Client().Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}()
		<-arrived
		disconnect()
		<-finished
		<-done
	}
	if served != 0 {
		t.Errorf("handler ran for %d of %d disconnected clients, want 0", served, 4*limit)
	}

	// Clients that stay connected still get the full limit.
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:1234" // the same client IP as above
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("request %d: status=%d, want %d", i+1, rec.Code, want)
		}
	}
}

func TestGin_DoneContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()
	for _, tt := range []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"canceled", canceled, 499},
		{"deadline exceeded", expired, http.StatusServiceUnavailable},
	} {
		served := false
		router := gingonic.New()
		router.Use(rgin.NewSimple(brokenLimiter{}))
		router.GET("/", func(*gingonic.Context) { served = true })
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(tt.ctx, http.MethodGet, "/", nil))
		if rec.Code != tt.want || served {
			t.Errorf("%s: status=%d served=%v, want %d and not served", tt.name, rec.Code, served, tt.want)
		}
	}
}
