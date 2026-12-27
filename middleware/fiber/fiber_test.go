package fiber_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rfiber "github.com/bshome19/rateshield/middleware/fiber"
	"github.com/bshome19/rateshield/store"
	gofiber "github.com/gofiber/fiber/v2"
)

func TestFiberMiddleware(t *testing.T) {
	memStore := store.NewMemory()
	defer func() { _ = memStore.Close() }()

	limiter, _ := rateshield.NewFixedWindow(rateshield.FixedWindowConfig{
		Limit:  2,
		Window: time.Minute,
		Store:  memStore,
	})

	app := gofiber.New()
	app.Use(rfiber.NewSimple(limiter))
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
		{"FiberKeyByHeader", rfiber.FiberKeyByHeader("X-User"), rfiber.KeyByHeader("X-User"), "header:ann"},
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

func TestFiber_NilLimiterPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a nil Limiter was accepted")
		}
	}()
	rfiber.NewSimple(nil)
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

func fiberStatus(t *testing.T, app *gofiber.App, headers map[string]string) int {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// Leaving out the header a limit is keyed by must not lift the limit.
func TestFiber_EmptyKeyFallsBackToClientIP(t *testing.T) {
	app := gofiber.New()
	app.Use(rfiber.New(rfiber.Config{Limiter: newLimiter(t, 1), KeyExtractor: rfiber.KeyByHeader("X-API-Key")}))
	app.Get("/", func(c *gofiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	for i, want := range []int{200, 429} {
		if got := fiberStatus(t, app, nil); got != want {
			t.Errorf("request %d: status %d, want %d", i+1, got, want)
		}
	}
}

func TestFiber_GroupsIPv6BySubnet(t *testing.T) {
	app := gofiber.New(gofiber.Config{ProxyHeader: "X-Client-IP"})
	app.Use(rfiber.NewSimple(newLimiter(t, 1)))
	app.Get("/", func(c *gofiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	for _, tt := range []struct {
		ip   string
		want int
	}{{"2001:db8:1:2::1", 200}, {"2001:db8:1:2::2", 429}, {"2001:db8:1:3::1", 200}} {
		if got := fiberStatus(t, app, map[string]string{"X-Client-IP": tt.ip}); got != tt.want {
			t.Errorf("client %s: status %d, want %d", tt.ip, got, tt.want)
		}
	}
}

// Fiber reuses the memory behind header strings between requests on a connection, so keys
// must be copied before a store keeps them.
func TestFiber_KeysSurviveRequestReuse(t *testing.T) {
	var seen []string // hooks may keep the key too, for example to log it later
	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
		rateshield.WithLimit(1),
		rateshield.WithWindow(24*time.Hour),
		rateshield.WithHooks(rateshield.Hooks{OnAllow: func(_ context.Context, key string, _ rateshield.Result) { seen = append(seen, key) }}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()
	app := gofiber.New(gofiber.Config{DisableStartupMessage: true})
	rawHeader := func(c *gofiber.Ctx) string { return c.Get("X-API-Key") } // shares Fiber's memory
	app.Use(rfiber.New(rfiber.Config{Limiter: limiter, KeyExtractor: rawHeader}))
	app.Get("/", func(c *gofiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })

	send := func(client *http.Client, key string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("X-API-Key", key)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	connect := func() *http.Client {
		tr := &http.Transport{}
		t.Cleanup(tr.CloseIdleConnections)
		return &http.Client{Transport: tr}
	}
	first, second := connect(), connect()
	for _, step := range []struct {
		conn *http.Client
		key  string
		want int
	}{
		{first, "client-a", http.StatusOK},
		{first, "client-b", http.StatusOK}, // overwrites the memory that held client-a
		{second, "client-a", http.StatusTooManyRequests},
	} {
		if got := send(step.conn, step.key); got != step.want {
			t.Errorf("%s: status %d, want %d", step.key, got, step.want)
		}
	}
	if want := []string{"client-a", "client-b"}; !slices.Equal(seen, want) {
		t.Errorf("hooks kept the keys %q, want %q", seen, want)
	}
}

func TestSkip_BypassesTheLimit(t *testing.T) {
	cfg := rfiber.Config{Limiter: newLimiter(t, 1), Skip: func(c *gofiber.Ctx) bool { return c.Path() == "/users/health" }}
	for _, step := range []struct {
		path string
		want int
	}{{"/users/1", 200}, {"/users/health", 200}, {"/users/health", 200}, {"/users/1", 429}} {
		if status, _, served := serve(t, cfg, step.path); status != step.want || served != (step.want == 200) {
			t.Errorf("%s: status=%d served=%v, want %d", step.path, status, served, step.want)
		}
	}
}

func TestKeyByUserID_FallsBackToClientIP(t *testing.T) {
	cfg := rfiber.Config{Limiter: newLimiter(t, 1), KeyExtractor: rfiber.KeyByUserID("X-User")}
	for i, want := range []int{200, 429} {
		if status, _, _ := serve(t, cfg, "/users/1"); status != want {
			t.Errorf("request %d: status %d, want %d", i+1, status, want)
		}
	}
}

// Fiber routes /login, /LOGIN and /login/ to the same handler by default, so they must share a limit.
func TestKeyByPath_MatchesFiberRouting(t *testing.T) {
	const limit = 3
	variants := []string{"/login", "/LOGIN", "/Login", "/login/", "/login//", "/LoGiN/"}
	tests := []struct {
		name string
		cfg  gofiber.Config
	}{
		{"default", gofiber.Config{}},
		{"case sensitive", gofiber.Config{CaseSensitive: true}},
		{"strict routing", gofiber.Config{StrictRouting: true}},
		{"case sensitive and strict", gofiber.Config{CaseSensitive: true, StrictRouting: true}},
	}
	for _, tt := range tests {
		for name, extract := range map[string]func(*gofiber.Ctx) string{"KeyByPath": rfiber.KeyByPath(), "KeyByIPAndPath": rfiber.KeyByIPAndPath()} {
			served := 0
			app := gofiber.New(tt.cfg)
			app.Use(rfiber.New(rfiber.Config{Limiter: newLimiter(t, limit), KeyExtractor: extract}))
			app.Get("/login", func(*gofiber.Ctx) error { served++; return nil })
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				for _, path := range variants {
					for range limit + 1 {
						req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
						resp, err := app.Test(req)
						if err != nil {
							t.Fatal(err)
						}
						_ = resp.Body.Close()
					}
				}
			}
			if served != limit {
				t.Errorf("%s, %s: handler ran %d times, want %d", tt.name, name, served, limit)
			}
		}
	}
}

func TestKeyByPath_KeepsDistinctRoutesApart(t *testing.T) {
	paths := func(cfg gofiber.Config, path string) (key string) {
		app := gofiber.New(cfg)
		app.Use(func(c *gofiber.Ctx) error { key = rfiber.KeyByPath()(c); return nil })
		resp, err := app.Test(httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return key
	}
	exact := gofiber.Config{CaseSensitive: true, StrictRouting: true}
	tests := []struct {
		cfg        gofiber.Config
		path, want string
	}{
		{gofiber.Config{}, "/", "POST:/"},
		{gofiber.Config{}, "/a/B/", "POST:/a/b"},
		{gofiber.Config{CaseSensitive: true}, "/a/B/", "POST:/a/B"},
		{gofiber.Config{StrictRouting: true}, "/a/B/", "POST:/a/b/"},
		{exact, "/a/B/", "POST:/a/B/"},
	}
	for _, tt := range tests {
		if got := paths(tt.cfg, tt.path); got != tt.want {
			t.Errorf("CaseSensitive=%v StrictRouting=%v %s: key %q, want %q", tt.cfg.CaseSensitive, tt.cfg.StrictRouting, tt.path, got, tt.want)
		}
	}
}

// An app can set its own deadline or cancellation. Requests it ends before the check must not run uncounted.
func TestFiber_DoneUserContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()
	for _, tt := range []struct {
		name       string
		ctx        context.Context
		strategy   rateshield.FailStrategy
		want       int
		wantServed bool
	}{
		{"canceled", canceled, rateshield.FailOpen, 499, false},
		{"deadline exceeded", expired, rateshield.FailOpen, http.StatusServiceUnavailable, false},
		{"canceled, fail closed", canceled, rateshield.FailClosed, http.StatusServiceUnavailable, false},
		{"only the store failed", context.Background(), rateshield.FailOpen, http.StatusOK, true},
	} {
		served := false
		app := gofiber.New()
		app.Use(func(c *gofiber.Ctx) error { c.SetUserContext(tt.ctx); return c.Next() })
		app.Use(rfiber.New(rfiber.Config{Limiter: brokenLimiter{}, FailStrategy: tt.strategy}))
		app.Get("/", func(*gofiber.Ctx) error { served = true; return nil })
		if got := fiberStatus(t, app, nil); got != tt.want || served != tt.wantServed {
			t.Errorf("%s: status=%d served=%v, want %d and %v", tt.name, got, served, tt.want, tt.wantServed)
		}
	}
}

// A header value must not match the key of a client that is limited by IP. app.Test uses 0.0.0.0.
func TestHeaderKeys_CannotUseUpAnIPsLimit(t *testing.T) {
	for name, extract := range map[string]func(*gofiber.Ctx) string{"KeyByHeader": rfiber.KeyByHeader("X-Key"), "KeyByUserID": rfiber.KeyByUserID("X-Key")} {
		app := gofiber.New()
		app.Use(rfiber.New(rfiber.Config{Limiter: newLimiter(t, 1), KeyExtractor: extract}))
		app.Get("/", func(*gofiber.Ctx) error { return nil })
		for _, value := range []string{"0.0.0.0", ""} {
			if got := fiberStatus(t, app, map[string]string{"X-Key": value}); got != http.StatusOK {
				t.Errorf("%s: header %q: status %d, want 200", name, value, got)
			}
		}
	}
}
