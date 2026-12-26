package rateshield

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"runtime"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

var allAlgorithms = []Algorithm{
	TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowLogAlgorithm, SlidingWindowCounterAlgorithm,
}

// quota returns options granting limit requests that do not refill during a test.
func quota(alg Algorithm, limit int64) []Option {
	if alg == TokenBucketAlgorithm {
		return []Option{WithAlgorithm(alg), WithRate(0.0001), WithCapacity(limit)}
	}
	return []Option{WithAlgorithm(alg), WithLimit(limit), WithWindow(24 * time.Hour)}
}

// An unusable policy must neither lift the limit nor fail the request.
func TestPolicyResolver_InvalidPolicyKeepsConfiguredLimit(t *testing.T) {
	policies := map[string]Policy{
		"zero value":   {},
		"zero limit":   {Rate: 0, Capacity: 0, Limit: 0, Window: time.Hour},
		"negative ttl": {Rate: 1, Capacity: 100, Limit: 100, Window: time.Hour, TTL: -1},
	}
	for _, alg := range allAlgorithms {
		for name, policy := range policies {
			t.Run(name, func(t *testing.T) {
				var hookErrs []error
				lim, err := New(append(quota(alg, 2),
					WithPolicyResolver(func(context.Context, string) (Policy, bool) { return policy, true }),
					WithHooks(Hooks{OnError: func(_ context.Context, key string, err error) {
						if key != "tenant" {
							t.Errorf("OnError key = %q, want tenant", key)
						}
						hookErrs = append(hookErrs, err)
					}}),
				)...)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				defer func() { _ = lim.Close() }()

				for i, want := range []bool{true, true, false} {
					res, err := lim.Allow(t.Context(), "tenant")
					if err != nil || res.Allowed != want || res.Limit != 2 {
						t.Fatalf("algorithm %d request %d: res=%+v err=%v, want allowed=%v with limit 2", alg, i+1, res, err, want)
					}
				}
				if len(hookErrs) != 3 {
					t.Fatalf("OnError called %d times, want 3", len(hookErrs))
				}
				if !errors.Is(hookErrs[0], ErrInvalidConfig) {
					t.Errorf("OnError err = %v, want ErrInvalidConfig", hookErrs[0])
				}
			})
		}
	}
}

// Closing one limiter must not break others that share its store.
func TestLimiterClose_LeavesCallerStoreOpen(t *testing.T) {
	for _, alg := range allAlgorithms {
		st := &closeCountingStore{Memory: store.NewMemory()}
		lim, err := New(append(quota(alg, 1), WithStore(st))...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := lim.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if st.closes != 0 {
			t.Errorf("algorithm %d: Close closed the caller's store", alg)
		}
		_ = st.Memory.Close()
	}
}

// The store New creates has a cleanup goroutine that Close must stop.
func TestLimiterClose_ClosesStoreCreatedByNew(t *testing.T) {
	const perAlgorithm = 25
	before := runtime.NumGoroutine()
	for _, alg := range allAlgorithms {
		for range perAlgorithm {
			lim, err := New(quota(alg, 1)...)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			for range 2 { // Close is idempotent
				if err := lim.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
			}
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+5 {
		t.Errorf("goroutines grew from %d to %d: Close left stores running", before, after)
	}
}

func TestKeyByIP_GroupsIPv6BySubnet(t *testing.T) {
	tests := []struct{ remoteAddr, want string }{
		{"[2001:db8:1:2::1]:443", "2001:db8:1:2::/64"},
		{"[2001:db8:1:2:ffff::9]:443", "2001:db8:1:2::/64"},
		{"[2001:db8:1:3::1]:443", "2001:db8:1:3::/64"},
		{"[fe80::1%eth0]:443", "fe80::/64"},
		{"[::ffff:192.0.2.1]:443", "192.0.2.1"},
		{"192.0.2.1:443", "192.0.2.1"},
		{"192.0.2.1", "192.0.2.1"},
		{"@", "@"},
	}
	for _, tt := range tests {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.RemoteAddr = tt.remoteAddr
		if got := KeyByIP(r); got != tt.want {
			t.Errorf("KeyByIP(%q) = %q, want %q", tt.remoteAddr, got, tt.want)
		}
	}
}

// Wider grouping must still apply on top of KeyByIP's /64.
func TestKeyByIPv6Prefix_WidensKeyByIP(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.RemoteAddr = "[2001:db8:1:2::1]:443"
	tests := []struct {
		bits int
		base KeyExtractor
		want string
	}{
		{48, nil, "2001:db8:1::/48"},
		{48, KeyByIP, "2001:db8:1::/48"},
		{128, nil, "2001:db8:1:2::1/128"},
		{128, KeyByExactIP, "2001:db8:1:2::1/128"},
		{128, KeyByIP, "2001:db8:1:2::/64"}, // cannot recover a narrower address
	}
	for _, tt := range tests {
		if got := KeyByIPv6Prefix(tt.bits, tt.base)(r); got != tt.want {
			t.Errorf("KeyByIPv6Prefix(%d) = %q, want %q", tt.bits, got, tt.want)
		}
	}
}

func TestNewTrustedIPExtractor_RejectsUnusableConfig(t *testing.T) {
	lan := netip.MustParsePrefix("10.0.0.0/8")
	tests := []struct {
		name string
		cfg  TrustedIPConfig
	}{
		{"nothing trusted", TrustedIPConfig{}},
		{"only IPv6 masking", TrustedIPConfig{IPv6PrefixBits: 64}},
		{"blank proxy", TrustedIPConfig{TrustedProxies: []string{" "}}},
		{"negative hops", TrustedIPConfig{TrustedHops: -1}},
		{"negative hops with proxies", TrustedIPConfig{TrustedHops: -1, TrustedProxies: []string{"10.0.0.0/8"}}},
		{"invalid prefix", TrustedIPConfig{TrustedProxyPrefixes: []netip.Prefix{lan, {}}}},
		{"hops and proxies", TrustedIPConfig{TrustedHops: 1, TrustedProxies: []string{"10.0.0.0/8"}}},
		{"hops and prefixes", TrustedIPConfig{TrustedHops: 1, TrustedProxyPrefixes: []netip.Prefix{lan}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if ext, err := NewTrustedIPExtractor(tt.cfg); !errors.Is(err, ErrInvalidConfig) || ext != nil {
				t.Errorf("extractor set=%v err=%v, want ErrInvalidConfig", ext != nil, err)
			}
		})
	}
	for _, cfg := range []TrustedIPConfig{
		{TrustedHops: 1},
		{TrustedProxies: []string{"10.0.0.0/8", "127.0.0.1"}},
		{TrustedProxyPrefixes: []netip.Prefix{lan}, IPv6PrefixBits: 64},
	} {
		if _, err := NewTrustedIPExtractor(cfg); err != nil {
			t.Errorf("valid config %+v rejected: %v", cfg, err)
		}
	}
}

// A user ID that looks like an address must not share that client's quota.
func TestKeyByUserAndEndpoint_UserCannotMatchAnIP(t *testing.T) {
	key := KeyByUserAndEndpoint("X-User-ID")
	anonymous := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	anonymous.RemoteAddr = "192.0.2.9:1"
	user := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	user.Header.Set("X-User-ID", "192.0.2.9")
	if a, u := key(anonymous), key(user); a == u {
		t.Errorf("anonymous client and user share key %q", a)
	}
}

// Behind a proxy, IPv6 clients must be grouped by /64 unless configured otherwise, as in KeyByIP.
func TestTrustedIPExtractors_GroupIPv6BySubnet(t *testing.T) {
	const (
		proxy  = "10.0.0.5:8080"
		client = "2001:db8:1:2::1"
	)
	build := func(cfg TrustedIPConfig) KeyExtractor {
		t.Helper()
		ext, err := NewTrustedIPExtractor(cfg)
		if err != nil {
			t.Fatalf("NewTrustedIPExtractor(%+v): %v", cfg, err)
		}
		return ext
	}
	lan := []string{"10.0.0.0/8"}
	proxies := build(TrustedIPConfig{TrustedProxies: lan})
	tests := []struct {
		name                    string
		ext                     KeyExtractor
		remoteAddr, header, val string
		want                    string
	}{
		{"hops", KeyByTrustedHops(1), proxy, "X-Forwarded-For", client, "2001:db8:1:2::/64"},
		{"hops, real IP header", KeyByTrustedHops(1), proxy, "X-Real-IP", client, "2001:db8:1:2::/64"},
		{"hops, no header", KeyByTrustedHops(1), "[" + client + "]:1", "", "", "2001:db8:1:2::/64"},
		{"invalid hops", KeyByTrustedHops(0), "[" + client + "]:1", "", "", "2001:db8:1:2::/64"},
		{"proxies", proxies, proxy, "X-Forwarded-For", client, "2001:db8:1:2::/64"},
		{"proxies, untrusted peer", proxies, "[" + client + "]:1", "", "", "2001:db8:1:2::/64"},
		{"proxies, IPv4 client", proxies, proxy, "X-Forwarded-For", "192.0.2.1", "192.0.2.1"},
		{"wider prefix", build(TrustedIPConfig{TrustedProxies: lan, IPv6PrefixBits: 48}), proxy, "X-Forwarded-For", client, "2001:db8:1::/48"},
		{"exact address", build(TrustedIPConfig{TrustedHops: 1, IPv6PrefixBits: 128}), proxy, "X-Forwarded-For", client, client + "/128"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.header != "" {
				r.Header.Set(tt.header, tt.val)
			}
			if got := tt.ext(r); got != tt.want {
				t.Errorf("key = %q, want %q", got, tt.want)
			}
		})
	}
}
