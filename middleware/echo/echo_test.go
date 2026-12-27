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
	"github.com/bshome19/rateshield/store"
	labstackecho "github.com/labstack/echo/v4"
)

func TestEchoMiddleware(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := rateshield.NewFixedWindow(rateshield.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	e := labstackecho.New()
	e.Use(recho.NewSimple(limiter))
	e.GET("/test", func(c labstackecho.Context) error {
		return c.String(http.StatusOK, "OK")
	})

	for i := 0; i < 2; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
		req.RemoteAddr = "10.0.0.3:1234"
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Echo: expected 200, got %d", rec.Code)
		}
	}

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/test", nil)
	req.RemoteAddr = "10.0.0.3:1234"
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("Echo: expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Errorf("Echo: expected Retry-After header on 429")
	}
}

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
		{"EchoKeyByHeader", recho.EchoKeyByHeader("X-User"), recho.KeyByHeader("X-User"), "header:ann"},
		{"EchoKeyByUserID", recho.EchoKeyByUserID("X-User"), recho.KeyByUserID("X-User"), "user:ann"},
		{"EchoKeyByPath", recho.EchoKeyByPath(), recho.KeyByRoute(), "GET:/users/:id"},
		{"EchoKeyByIPAndPath", recho.EchoKeyByIPAndPath(), recho.KeyByIPAndRoute(), "192.0.2.1:GET:/users/:id"},
		{"EchoKeyByParam", recho.EchoKeyByParam("id"), recho.KeyByParam("id"), "param:1"},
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

func TestEcho_NilLimiterPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a nil Limiter was accepted")
		}
	}()
	recho.NewSimple(nil)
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
	e.Use(recho.New(recho.Config{Limiter: newLimiter(t, 1), KeyExtractor: recho.KeyByHeader("X-API-Key")}))
	e.GET("/", func(c labstackecho.Context) error { return c.NoContent(http.StatusOK) })
	for i, want := range []int{200, 429} {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		if w.Code != want {
			t.Errorf("request %d: status %d, want %d", i+1, w.Code, want)
		}
	}
}

func TestSkip_BypassesTheLimit(t *testing.T) {
	skip := func(c labstackecho.Context) bool { return c.Param("id") == "health" }
	for name, cfg := range map[string]recho.Config{"Skip": {Skip: skip}, "Skipper": {Skipper: skip}} {
		cfg.Limiter = newLimiter(t, 1)
		for _, step := range []struct {
			path string
			want int
		}{{"/users/1", 200}, {"/users/health", 200}, {"/users/health", 200}, {"/users/1", 429}} {
			if status, _, served := serve(t, cfg, step.path); status != step.want || served != (step.want == 200) {
				t.Errorf("%s %s: status=%d served=%v, want %d", name, step.path, status, served, step.want)
			}
		}
	}
}

func TestKeyByUserID_FallsBackToClientIP(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	c := labstackecho.New().NewContext(req, httptest.NewRecorder())
	if got := recho.KeyByUserID("X-User")(c); got != "192.0.2.1" {
		t.Errorf("key = %q, want the client IP", got)
	}
}

// Clients that disconnect before the limit is checked must not reach the handler uncounted.
func TestEcho_DisconnectedClientsDoNotBypassTheLimit(t *testing.T) {
	const limit = 3
	served := 0
	finished := make(chan struct{})
	router := labstackecho.New()
	router.Use(recho.NewSimple(newLimiter(t, limit)))
	router.GET("/", func(labstackecho.Context) error { served++; return nil })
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

func TestEcho_DoneContext(t *testing.T) {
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
		router := labstackecho.New()
		router.Use(recho.NewSimple(brokenLimiter{}))
		router.GET("/", func(labstackecho.Context) error { served = true; return nil })
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(tt.ctx, http.MethodGet, "/", nil))
		if rec.Code != tt.want || served {
			t.Errorf("%s: status=%d served=%v, want %d and not served", tt.name, rec.Code, served, tt.want)
		}
	}
}

// HEAD must not get its own limit on a route that also accepts GET.
func TestKeyByRoute_CountsHeadAsGet(t *testing.T) {
	const limit = 3
	for name, extract := range map[string]func(labstackecho.Context) string{"KeyByRoute": recho.KeyByRoute(), "KeyByIPAndRoute": recho.KeyByIPAndRoute()} {
		served := 0
		router := labstackecho.New()
		router.Use(recho.New(recho.Config{Limiter: newLimiter(t, limit), KeyExtractor: extract}))
		router.Any("/", func(labstackecho.Context) error { served++; return nil })
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			for range limit + 1 {
				router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), method, "/", nil))
			}
		}
		if served != limit {
			t.Errorf("%s: handler ran %d times, want %d", name, served, limit)
		}
	}
}

// Values that clients choose must not match the key of a client that is limited by IP.
func TestClientValues_CannotUseUpAnIPsLimit(t *testing.T) {
	for name, extract := range map[string]func(labstackecho.Context) string{
		"KeyByHeader": recho.KeyByHeader("X-Key"), "KeyByParam": recho.KeyByParam("id"), "KeyByUserID": recho.KeyByUserID("X-Key"),
	} {
		router := labstackecho.New()
		router.Use(recho.New(recho.Config{Limiter: newLimiter(t, 1), KeyExtractor: extract}))
		ok := func(labstackecho.Context) error { return nil }
		router.GET("/users/:id", ok)
		router.GET("/login", ok)
		for _, step := range []struct{ from, path, header string }{
			{"198.51.100.1", "/users/203.0.113.8", "203.0.113.8"},
			{"203.0.113.8", "/login", ""},
		} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, step.path, nil)
			req.RemoteAddr = step.from + ":1"
			req.Header.Set("X-Key", step.header)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("%s: %s from %s: status %d, want 200", name, step.path, step.from, rec.Code)
			}
		}
	}
}
