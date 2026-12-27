package rateshield

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

// A client must not get a fresh limit for each method it makes up, or for HEAD on a GET route.
func TestKeyByEndpoint_ClientCannotChooseNewMethods(t *testing.T) {
	key := func(method string) string {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil)
		r.Method = method
		return KeyByEndpoint(r)
	}
	for method, want := range map[string]string{
		"GET": "GET:/x", "HEAD": "GET:/x", "POST": "POST:/x", "PUT": "PUT:/x", "PATCH": "PATCH:/x", "DELETE": "DELETE:/x",
		"CONNECT": "CONNECT:/x", "OPTIONS": "OPTIONS:/x", "TRACE": "TRACE:/x",
		"FOO": "OTHER:/x", "BAR": "OTHER:/x", "get": "OTHER:/x", "PROPFIND": "OTHER:/x",
	} {
		if got := key(method); got != want {
			t.Errorf("method %q: key %q, want %q", method, got, want)
		}
	}
}

// An unreadable X-Forwarded-For entry must not make the extractor use one the client wrote.
func TestTrustedIPExtractor_UnreadableEntriesDoNotExposeForgedOnes(t *testing.T) {
	const peer, forged, client = "10.0.0.1", "198.51.100.1", "203.0.113.8"
	proxies, oneHop, twoHops := TrustedIPConfig{TrustedProxies: []string{"10.0.0.0/8"}}, TrustedIPConfig{TrustedHops: 1}, TrustedIPConfig{TrustedHops: 2}
	tests := []struct {
		name     string
		cfg      TrustedIPConfig
		xff, xri string
		want     string
	}{
		{"proxies: last entry unreadable", proxies, forged + ", unknown", "", peer},
		{"proxies: unreadable before a trusted proxy", proxies, forged + ", unknown, 10.0.0.2", "", peer},
		{"proxies: X-Real-IP is no substitute", proxies, "unknown", forged, peer},
		{"proxies: unreadable entry the client wrote", proxies, "junk, " + client, "", client},
		{"proxies: empty entries are ignored", proxies, client + ", ,", "", client},
		{"proxies: nothing but separators", proxies, ", ,", client, client},
		{"hops: last entry unreadable", oneHop, forged + ", unknown", "", peer},
		{"hops: X-Real-IP is no substitute", oneHop, "unknown", forged, peer},
		{"hops: unreadable entry the client wrote", oneHop, "junk, " + client, "", client},
		{"hops: unreadable proxy entry keeps its position", twoHops, forged + ", " + client + ", unknown", "", client},
	}
	for _, tt := range tests {
		extract, err := NewTrustedIPExtractor(tt.cfg)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = peer + ":1234"
		r.Header.Set("X-Forwarded-For", tt.xff)
		if tt.xri != "" {
			r.Header.Set("X-Real-IP", tt.xri)
		}
		if got := extract(r); got != tt.want {
			t.Errorf("%s: key %q, want %q", tt.name, got, tt.want)
		}
	}
}

// keyRecorder records the keys that reach the store.
type keyRecorder struct {
	*store.Memory
	keys []string
}

func (s *keyRecorder) AllowTokenBucket(ctx context.Context, r store.TokenBucketRequest) (store.EvalResult, error) {
	s.keys = append(s.keys, r.Key)
	return s.Memory.AllowTokenBucket(ctx, r)
}

func (s *keyRecorder) AllowFixedWindow(ctx context.Context, r store.WindowRequest) (store.EvalResult, error) {
	s.keys = append(s.keys, r.Key)
	return s.Memory.AllowFixedWindow(ctx, r)
}

func (s *keyRecorder) AllowSlidingWindowCounter(ctx context.Context, r store.WindowRequest) (store.EvalResult, error) {
	s.keys = append(s.keys, r.Key)
	return s.Memory.AllowSlidingWindowCounter(ctx, r)
}

func (s *keyRecorder) AllowSlidingWindowLog(ctx context.Context, r store.WindowRequest) (store.EvalResult, error) {
	s.keys = append(s.keys, r.Key)
	return s.Memory.AllowSlidingWindowLog(ctx, r)
}

func TestLongKeys_AreStoredShortAndStaySeparate(t *testing.T) {
	short, long := strings.Repeat("k", 256), strings.Repeat("k", 100_000)
	for _, algorithm := range []Algorithm{TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowCounterAlgorithm, SlidingWindowLogAlgorithm} {
		for _, name := range []string{"", "api"} {
			t.Run(fmt.Sprint(algorithm, " ", name), func(t *testing.T) {
				s := &keyRecorder{Memory: store.NewMemory()}
				defer func() { _ = s.Close() }()
				var hookKey string
				opts := []Option{WithAlgorithm(algorithm), WithStore(s), WithName(name),
					WithHooks(Hooks{OnAllow: func(_ context.Context, key string, _ Result) { hookKey = key }})}
				if algorithm == TokenBucketAlgorithm {
					opts = append(opts, WithRate(0.0001), WithCapacity(1))
				} else {
					opts = append(opts, WithLimit(1), WithWindow(24*time.Hour))
				}
				lim, err := New(opts...)
				if err != nil {
					t.Fatal(err)
				}
				allowed := func(key string) bool {
					t.Helper()
					res, err := lim.Allow(t.Context(), key)
					if err != nil {
						t.Fatal(err)
					}
					return res.Allowed
				}

				if !allowed(long) || allowed(long) {
					t.Error("a long key does not have a limit of 1")
				}
				if hookKey != long {
					t.Errorf("hook saw a key of %d bytes, want the caller's key", len(hookKey))
				}
				if !allowed(long[1:]) || !allowed(long+"x") {
					t.Error("different long keys share a limit")
				}
				if err := lim.Reset(t.Context(), long); err != nil || !allowed(long) {
					t.Errorf("Reset did not restore a long key (err=%v)", err)
				}
				for _, key := range s.keys {
					if len(key) > 100 {
						t.Errorf("the store got a key of %d bytes", len(key))
					}
				}

				allowed(short)
				want := short
				if name != "" {
					want = name + ":" + short
				}
				if got := s.keys[len(s.keys)-1]; got != want {
					t.Errorf("a 256-byte key was changed to %q", got)
				}
			})
		}
	}
}

// Keys are often slices of a request's URL. Storing them must not keep the whole URL in memory.
func TestMemory_DoesNotRetainWhatKeysWereCutFrom(t *testing.T) {
	const keys, size = 100, 1 << 20
	for _, algorithm := range []Algorithm{TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowCounterAlgorithm, SlidingWindowLogAlgorithm} {
		opts := []Option{WithAlgorithm(algorithm), WithLimit(5), WithWindow(time.Hour)}
		if algorithm == TokenBucketAlgorithm {
			opts = []Option{WithAlgorithm(algorithm), WithRate(1), WithCapacity(5)}
		}
		lim, err := New(opts...)
		if err != nil {
			t.Fatal(err)
		}
		heap := func() uint64 {
			var m runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&m)
			return m.HeapAlloc
		}
		before := heap()
		for i := range keys {
			url := fmt.Sprintf("%08d", i) + strings.Repeat("x", size)
			if _, err := lim.Allow(t.Context(), url[:8]); err != nil {
				t.Fatal(err)
			}
		}
		if after := heap(); after > before+keys*size/4 {
			t.Errorf("%v: %d short keys keep %d MB alive", algorithm, keys, (after-before)>>20)
		}
		_ = lim.Close()
	}
}
