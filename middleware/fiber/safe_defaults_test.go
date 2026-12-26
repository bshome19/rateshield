package fiber_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	rfiber "github.com/bshome19/rateshield/middleware/fiber"
	gofiber "github.com/gofiber/fiber/v2"
)

func TestFiber_NilLimiterPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a nil Limiter was accepted")
		}
	}()
	rfiber.FiberSimple(nil)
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
	app.Use(rfiber.Fiber(rfiber.FiberConfig{Limiter: newLimiter(t, 1), KeyExtractor: rfiber.FiberKeyByHeader("X-API-Key")}))
	app.Get("/", func(c *gofiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	for i, want := range []int{200, 429} {
		if got := fiberStatus(t, app, nil); got != want {
			t.Errorf("request %d: status %d, want %d", i+1, got, want)
		}
	}
}

func TestFiber_GroupsIPv6BySubnet(t *testing.T) {
	app := gofiber.New(gofiber.Config{ProxyHeader: "X-Client-IP"})
	app.Use(rfiber.FiberSimple(newLimiter(t, 1)))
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
	app := gofiber.New(gofiber.Config{DisableStartupMessage: true})
	app.Use(rfiber.Fiber(rfiber.FiberConfig{Limiter: newLimiter(t, 1), KeyExtractor: rfiber.FiberKeyByHeader("X-API-Key")}))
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
}
