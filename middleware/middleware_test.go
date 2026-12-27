package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
)

func createTestLimiter(t *testing.T, capacity int64) (rateshield.Limiter, *store.Memory) {
	memStore := store.NewMemory()

	limiter, err := rateshield.NewTokenBucket(rateshield.TokenBucketConfig{
		Rate:     10,
		Capacity: capacity,
		Store:    memStore,
	})
	if err != nil {
		t.Fatalf("Failed to create limiter: %v", err)
	}

	return limiter, memStore
}

func TestStdlib_AllowedRequest(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 10)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()

	middleware(handler).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	body := rr.Body.String()
	if body != "OK" {
		t.Errorf("Expected body 'OK', got '%s'", body)
	}
}

func TestStdlib_RateLimitHeaders(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 10)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()

	middleware(handler).ServeHTTP(rr, req)

	// Check all rate limit headers exist
	if rr.Header().Get("X-RateLimit-Limit") == "" {
		t.Error("Missing X-RateLimit-Limit header")
	}
	if rr.Header().Get("X-RateLimit-Remaining") == "" {
		t.Error("Missing X-RateLimit-Remaining header")
	}
	if rr.Header().Get("X-RateLimit-Reset") == "" {
		t.Error("Missing X-RateLimit-Reset header")
	}
}

func TestStdlib_RateLimited(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 2)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	// First 2 requests should succeed
	for i := 0; i < 2; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.RemoteAddr = "192.168.1.1:12345"
		rr := httptest.NewRecorder()
		middleware(handler).ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("Request %d: Expected 200, got %d", i+1, rr.Code)
		}
	}

	// 3rd request should be rate limited
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("Expected 429, got %d", rr.Code)
	}

	// Check Retry-After header
	if rr.Header().Get("Retry-After") == "" {
		t.Error("Missing Retry-After header")
	}
}

func TestStdlib_RateLimitedResponseBody(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 1)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	// First request
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	// Second request (rate limited)
	rr = httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	// Check response body contains error
	body := rr.Body.String()
	if body == "" {
		t.Error("Expected non-empty response body")
	}
}

func TestStdlib_Skip(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 1)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
		Skip: func(r *http.Request) bool {
			return r.URL.Path == "/health"
		},
	})

	// Exhaust limit on regular endpoint
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/api", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	// Second request should be limited
	rr = httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("Expected 429 on /api, got %d", rr.Code)
	}

	// Health endpoint should always work (skipped)
	for i := 0; i < 10; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/health", nil)
		req.RemoteAddr = "192.168.1.1:12345"
		rr := httptest.NewRecorder()
		middleware(handler).ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Errorf("Health request %d: Expected 200, got %d", i+1, rr.Code)
		}
	}
}

func TestStdlib_SkipMultiplePaths(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 1)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
		Skip: func(r *http.Request) bool {
			return r.URL.Path == "/health" || r.URL.Path == "/metrics"
		},
	})

	// Both /health and /metrics should be skipped
	paths := []string{"/health", "/metrics"}
	for _, path := range paths {
		for i := 0; i < 5; i++ {
			req := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
			req.RemoteAddr = "192.168.1.1:12345"
			rr := httptest.NewRecorder()
			middleware(handler).ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Errorf("Path %s request %d: Expected 200, got %d", path, i+1, rr.Code)
			}
		}
	}
}

func TestStdlib_CustomKeyExtractor(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 2)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter:      limiter,
		KeyExtractor: rateshield.KeyByHeader("X-API-Key"),
	})

	// Exhaust limit for API key 1
	for i := 0; i < 2; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.Header.Set("X-API-Key", "key1")
		rr := httptest.NewRecorder()
		middleware(handler).ServeHTTP(rr, req)
	}

	// API key 1 should be limited
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.Header.Set("X-API-Key", "key1")
	rr := httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("Expected 429 for key1, got %d", rr.Code)
	}

	// API key 2 should still work
	req = httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.Header.Set("X-API-Key", "key2")
	rr = httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("Expected 200 for key2, got %d", rr.Code)
	}
}

func TestStdlib_CustomDeniedHandler(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 1)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	customError := map[string]interface{}{
		"custom": true,
		"error":  "custom rate limit error",
		"code":   429,
	}

	middleware := Stdlib(Config{
		Limiter: limiter,
		DeniedHandler: func(w http.ResponseWriter, r *http.Request, result rateshield.Result) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Custom-Header", "custom-value")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(customError)
		},
	})

	// First request
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	// Second request (should use the custom denied handler)
	rr = httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("Expected 429, got %d", rr.Code)
	}

	// Check custom header
	if rr.Header().Get("X-Custom-Header") != "custom-value" {
		t.Error("Custom header not set")
	}

	var response map[string]interface{}
	_ = json.NewDecoder(rr.Body).Decode(&response)

	if response["custom"] != true {
		t.Error("Custom denied handler not called")
	}
}

func TestStdlib_HeaderValues(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 5)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()
	middleware(handler).ServeHTTP(rr, req)

	// Check header values
	limit, err := strconv.ParseInt(rr.Header().Get("X-RateLimit-Limit"), 10, 64)
	if err != nil {
		t.Fatalf("Failed to parse X-RateLimit-Limit: %v", err)
	}
	if limit != 5 {
		t.Errorf("Expected limit 5, got %d", limit)
	}

	remaining, err := strconv.ParseInt(rr.Header().Get("X-RateLimit-Remaining"), 10, 64)
	if err != nil {
		t.Fatalf("Failed to parse X-RateLimit-Remaining: %v", err)
	}
	if remaining != 4 {
		t.Errorf("Expected remaining 4, got %d", remaining)
	}

	resetStr := rr.Header().Get("X-RateLimit-Reset")
	if resetStr == "" {
		t.Fatal("X-RateLimit-Reset header is empty")
	}

	reset, err := strconv.ParseInt(resetStr, 10, 64)
	if err != nil {
		t.Fatalf("Failed to parse X-RateLimit-Reset: %v", err)
	}

	now := time.Now().Unix()
	if reset < now-1 {
		t.Errorf("Reset time %d is too far in the past (now: %d)", reset, now)
	}
	if reset > now+60 {
		t.Errorf("Reset time %d is too far in the future (now: %d)", reset, now)
	}
}

func TestStdlib_DecrementingRemaining(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 5)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	// Track remaining values
	for i := 0; i < 5; i++ {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.RemoteAddr = "192.168.1.1:12345"
		rr := httptest.NewRecorder()
		middleware(handler).ServeHTTP(rr, req)

		remaining, _ := strconv.ParseInt(rr.Header().Get("X-RateLimit-Remaining"), 10, 64)
		expected := int64(4 - i)
		if remaining != expected {
			t.Errorf("Request %d: Expected remaining %d, got %d", i+1, expected, remaining)
		}
	}
}

func TestStdlibSimple(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 5)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := StdlibSimple(limiter)

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "192.168.1.1:12345"
	rr := httptest.NewRecorder()

	middleware(handler).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected 200, got %d", rr.Code)
	}

	// Should have rate limit headers
	if rr.Header().Get("X-RateLimit-Limit") == "" {
		t.Error("Missing rate limit headers in simple middleware")
	}
}

func TestStdlib_DefaultKeyExtractor(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 2)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// No custom key extractor - should use KeyByIP
	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	// Different IPs should have separate limits
	ips := []string{"1.1.1.1:1234", "2.2.2.2:1234"}
	for _, ip := range ips {
		for i := 0; i < 2; i++ {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = ip
			rr := httptest.NewRecorder()
			middleware(handler).ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Errorf("IP %s request %d: Expected 200, got %d", ip, i+1, rr.Code)
			}
		}
	}
}

func TestStdlib_MethodsAndPaths(t *testing.T) {
	// Use a large capacity so we don't hit the rate limit
	limiter, memStore := createTestLimiter(t, 100)
	defer func() { _ = memStore.Close() }()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	middleware := Stdlib(Config{
		Limiter: limiter,
	})

	methods := []string{"GET", "POST", "PUT", "DELETE", "PATCH"}
	paths := []string{"/", "/api", "/api/users", "/api/users/123"}

	for _, method := range methods {
		for _, path := range paths {
			req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
			req.RemoteAddr = "192.168.1.1:12345"
			rr := httptest.NewRecorder()
			middleware(handler).ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Errorf("%s %s: Expected 200, got %d", method, path, rr.Code)
			}
		}
	}
}

func TestConfig_Defaults(t *testing.T) {
	limiter, memStore := createTestLimiter(t, 5)
	defer func() { _ = memStore.Close() }()

	// Empty config except limiter
	cfg := Config{
		Limiter: limiter,
	}

	if cfg.KeyExtractor != nil {
		t.Error("KeyExtractor should be nil by default")
	}
	if cfg.DeniedHandler != nil {
		t.Error("DeniedHandler should be nil by default")
	}
	if cfg.Skip != nil {
		t.Error("Skip should be nil by default")
	}
}

func TestSetRateLimitHeaders(t *testing.T) {
	resetAt := time.Now().Add(time.Minute)
	result := rateshield.Result{Limit: 100, Remaining: 95, ResetAt: resetAt}

	for name, set := range map[string]func(http.ResponseWriter, rateshield.Result){
		"SetRateLimitHeaders":      SetRateLimitHeaders,
		"SetRateLimitHeadersValue": SetRateLimitHeadersValue, //nolint:staticcheck // must keep working until v1.0.0
	} {
		t.Run(name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			set(rr, result)
			for header, want := range map[string]string{
				"X-RateLimit-Limit":     "100",
				"X-RateLimit-Remaining": "95",
				"X-RateLimit-Reset":     strconv.FormatInt(resetAt.Unix(), 10),
				"RateLimit-Limit":       "100",
				"RateLimit-Remaining":   "95",
				"RateLimit-Reset":       "60",
			} {
				if got := rr.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}

func TestDefaultDeniedHandler(t *testing.T) {
	result := rateshield.Result{
		RetryAfter: 30 * time.Second,
	}

	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	rr := httptest.NewRecorder()

	DefaultDeniedHandler(rr, req, result)

	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("Expected 429, got %d", rr.Code)
	}

	if rr.Header().Get("Content-Type") != "application/json" {
		t.Error("Content-Type should be application/json")
	}

	if rr.Header().Get("Retry-After") != "30" {
		t.Errorf("Retry-After should be 30, got %s", rr.Header().Get("Retry-After"))
	}
}

func TestFormatRetryAfterSeconds_SubSecondCeiling(t *testing.T) {
	cases := []struct {
		dur  time.Duration
		want int64
	}{
		{-time.Second, 0},
		{0, 0},
		{250 * time.Millisecond, 1},
		{1000 * time.Millisecond, 1},
		{1200 * time.Millisecond, 2},
	}
	for _, tc := range cases {
		if got := FormatRetryAfterSeconds(tc.dur); got != tc.want {
			t.Errorf("FormatRetryAfterSeconds(%v) = %d, want %d", tc.dur, got, tc.want)
		}
	}
}

func TestFormatDeniedRetryAfterSeconds_ClampsZeroToOne(t *testing.T) {
	cases := []struct {
		dur  time.Duration
		want int64
	}{
		{-time.Second, 1},
		{0, 1},
		{100 * time.Millisecond, 1},
		{1200 * time.Millisecond, 2},
	}
	for _, tc := range cases {
		if got := FormatDeniedRetryAfterSeconds(tc.dur); got != tc.want {
			t.Errorf("FormatDeniedRetryAfterSeconds(%v) = %d, want %d", tc.dur, got, tc.want)
		}
	}
}

func TestDefaultErrorHandler_NilResult(t *testing.T) {
	rr := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	DefaultErrorHandler(rr, req, nil) //nolint:staticcheck // covers the deprecated name
	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("expected status 429 for nil result, got %d", rr.Code)
	}
	if rr.Header().Get("Retry-After") != "1" {
		t.Errorf("expected Retry-After: 1 for nil result, got %q", rr.Header().Get("Retry-After"))
	}
	if got := rr.Body.String(); got != `{"error":"rate limit exceeded","retry_after":1}` {
		t.Errorf("unexpected body for nil result: %q", got)
	}
}

var errStoreDown = errors.New("store down")

type brokenLimiter struct{ rateshield.Limiter }

func (brokenLimiter) Allow(context.Context, string) (rateshield.Result, error) {
	return rateshield.Result{}, errStoreDown
}

func serve(t *testing.T, cfg Config, path string) (status int, header http.Header, served bool) {
	t.Helper()
	h := Stdlib(cfg)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec.Code, rec.Header(), served
}

func TestStoreErrorHandling(t *testing.T) {
	var got error
	custom := func(w http.ResponseWriter, _ *http.Request, err error) {
		got = err
		w.WriteHeader(http.StatusTeapot)
	}
	tests := []struct {
		name       string
		cfg        Config
		wantStatus int
		wantServed bool
		wantErr    error
	}{
		{"fail open by default", Config{}, http.StatusOK, true, nil},
		{"fail closed", Config{FailStrategy: rateshield.FailClosed}, http.StatusServiceUnavailable, false, nil},
		{"custom handler", Config{FailStrategy: rateshield.FailClosed, StoreErrorHandler: custom}, http.StatusTeapot, false, errStoreDown},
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
	Stdlib(Config{Limiter: brokenLimiter{}, StoreErrorHandler: custom})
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
	cfg := Config{
		Limiter: fixedLimiter{res: denied},
		DeniedHandler: func(w http.ResponseWriter, _ *http.Request, result rateshield.Result) {
			got = result
			w.WriteHeader(http.StatusTeapot)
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
