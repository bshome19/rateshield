package rateshield

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestKeyByIP(t *testing.T) {
	for _, tt := range []struct {
		name          string
		remoteAddr    string
		xForwardedFor string
		xRealIP       string
		expectedKey   string
	}{
		{
			name:        "simple remote addr",
			remoteAddr:  "192.168.1.1:12345",
			expectedKey: "192.168.1.1",
		},
		{
			name:        "remote addr without port",
			remoteAddr:  "192.168.1.1",
			expectedKey: "192.168.1.1",
		},
		{
			name:          "ignores spoofed x-forwarded-for by default",
			remoteAddr:    "10.0.0.1:12345",
			xForwardedFor: "203.0.113.195",
			expectedKey:   "10.0.0.1",
		},
		{
			name:          "ignores multiple spoofed x-forwarded-for by default",
			remoteAddr:    "10.0.0.1:12345",
			xForwardedFor: "203.0.113.195, 70.41.3.18, 150.172.238.178",
			expectedKey:   "10.0.0.1",
		},
		{
			name:        "ignores spoofed x-real-ip by default",
			remoteAddr:  "10.0.0.1:12345",
			xRealIP:     "203.0.113.195",
			expectedKey: "10.0.0.1",
		},
		{
			name:          "ignores both forwarding headers by default",
			remoteAddr:    "10.0.0.1:12345",
			xForwardedFor: "1.1.1.1",
			xRealIP:       "2.2.2.2",
			expectedKey:   "10.0.0.1",
		},
		{
			name:        "ipv6 address",
			remoteAddr:  "[::1]:12345",
			expectedKey: "::/64",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.xForwardedFor != "" {
				req.Header.Set("X-Forwarded-For", tt.xForwardedFor)
			}
			if tt.xRealIP != "" {
				req.Header.Set("X-Real-IP", tt.xRealIP)
			}

			key := KeyByIP(req)
			if key != tt.expectedKey {
				t.Errorf("KeyByIP() = %q, want %q", key, tt.expectedKey)
			}
		})
	}
}

func TestKeyByEndpoint(t *testing.T) {
	tests := []struct {
		name        string
		method      string
		path        string
		expectedKey string
	}{
		{
			name:        "GET root",
			method:      "GET",
			path:        "/",
			expectedKey: "GET:/",
		},
		{
			name:        "POST api",
			method:      "POST",
			path:        "/api/users",
			expectedKey: "POST:/api/users",
		},
		{
			name:        "DELETE with id",
			method:      "DELETE",
			path:        "/api/users/123",
			expectedKey: "DELETE:/api/users/123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil)
			key := KeyByEndpoint(req)
			if key != tt.expectedKey {
				t.Errorf("KeyByEndpoint() = %q, want %q", key, tt.expectedKey)
			}
		})
	}
}

func TestKeyByHeader(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.Header.Set("X-API-Key", "my-api-key-123")
	req.Header.Set("Authorization", "Bearer token123")

	extractor := KeyByHeader("X-API-Key")
	key := extractor(req)
	if key != "my-api-key-123" {
		t.Errorf("KeyByHeader() = %q, want %q", key, "my-api-key-123")
	}

	extractor = KeyByHeader("Authorization")
	key = extractor(req)
	if key != "Bearer token123" {
		t.Errorf("KeyByHeader() = %q, want %q", key, "Bearer token123")
	}

	extractor = KeyByHeader("Non-Existent")
	key = extractor(req)
	if key != "" {
		t.Errorf("KeyByHeader() = %q, want empty string", key)
	}
}

func TestKeyByIPAndEndpoint(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/data", nil)
	req.RemoteAddr = "192.168.1.100:54321"

	key := KeyByIPAndEndpoint(req)
	expected := "192.168.1.100:POST:/api/data"
	if key != expected {
		t.Errorf("KeyByIPAndEndpoint() = %q, want %q", key, expected)
	}
}

func TestKeyByUserID(t *testing.T) {
	tests := []struct {
		name        string
		headerValue string
		remoteAddr  string
		expectedKey string
	}{
		{
			name:        "with user id",
			headerValue: "user-456",
			remoteAddr:  "10.0.0.1:12345",
			expectedKey: "user:user-456",
		},
		{
			name:        "without user id fallback to ip",
			headerValue: "",
			remoteAddr:  "10.0.0.1:12345",
			expectedKey: "10.0.0.1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.headerValue != "" {
				req.Header.Set("X-User-ID", tt.headerValue)
			}

			extractor := KeyByUserID("X-User-ID")
			key := extractor(req)
			if key != tt.expectedKey {
				t.Errorf("KeyByUserID() = %q, want %q", key, tt.expectedKey)
			}
		})
	}
}

func TestKeyByUserAndEndpoint(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/api/profile", nil)
	req.RemoteAddr = "10.0.0.1:12345"
	req.Header.Set("X-User-ID", "john123")

	extractor := KeyByUserAndEndpoint("X-User-ID")
	key := extractor(req)
	expected := "user:john123:GET:/api/profile"
	if key != expected {
		t.Errorf("KeyByUserAndEndpoint() = %q, want %q", key, expected)
	}

	// Without user ID
	req2 := httptest.NewRequestWithContext(t.Context(), "GET", "/api/profile", nil)
	req2.RemoteAddr = "10.0.0.1:12345"

	key = extractor(req2)
	expected = "10.0.0.1:GET:/api/profile"
	if key != expected {
		t.Errorf("KeyByUserAndEndpoint() = %q, want %q", key, expected)
	}
}

func TestTrustedIPExtractor_AntiSpoofing(t *testing.T) {
	// 1. Trusted CIDRs mode
	ext, err := NewTrustedIPExtractor(TrustedIPConfig{
		TrustedProxies: []string{"10.0.0.0/8", "127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("NewTrustedIPExtractor failed: %v", err)
	}

	// Spoofed XFF from untrusted direct client must be ignored
	directSpoof := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	directSpoof.RemoteAddr = "203.0.113.50:4444"
	directSpoof.Header.Set("X-Forwarded-For", "9.9.9.9, 8.8.8.8")
	if got := ext(directSpoof); got != "203.0.113.50" {
		t.Errorf("untrusted peer used spoofed XFF: got %q, want 203.0.113.50", got)
	}

	// Attacker spoofed prefix behind trusted Render/ALB proxy -> picks rightmost untrusted IP
	proxied := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	proxied.RemoteAddr = "10.1.2.3:8080"
	proxied.Header.Set("X-Forwarded-For", "9.9.9.9, 198.51.100.77, 10.0.0.5")
	if got := ext(proxied); got != "198.51.100.77" {
		t.Errorf("trusted peer did not strip rightmost trusted hops: got %q, want 198.51.100.77", got)
	}

	// Garbage XFF header falls back to RemoteAddr
	garbage := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	garbage.RemoteAddr = "10.1.2.3:8080"
	garbage.Header.Set("X-Forwarded-For", "not-an-ip")
	if got := ext(garbage); got != "10.1.2.3" {
		t.Errorf("invalid XFF should fallback to RemoteAddr, got %q", got)
	}

	// 2. TrustedHops=1 mode (single PaaS edge proxy)
	hopsExt := KeyByTrustedHops(1)
	edgeReq := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	edgeReq.RemoteAddr = "100.64.0.1:9000"
	edgeReq.Header.Set("X-Forwarded-For", "1.2.3.4, 198.51.100.88")
	if got := hopsExt(edgeReq); got != "198.51.100.88" {
		t.Errorf("KeyByTrustedHops(1) picked wrong IP: got %q, want 198.51.100.88", got)
	}

	// 3. Invalid CIDR rejected
	if _, err := NewTrustedIPExtractor(TrustedIPConfig{TrustedProxies: []string{"bad-cidr/99"}}); err == nil {
		t.Errorf("expected error for invalid CIDR")
	}

	// 4. Pre-parsed TrustedProxyPrefixes + IPv6 /64 prefix masking
	v6Ext, err := NewTrustedIPExtractor(TrustedIPConfig{
		TrustedProxyPrefixes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		IPv6PrefixBits:       64,
	})
	if err != nil {
		t.Fatalf("NewTrustedIPExtractor IPv6 failed: %v", err)
	}
	v6Req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	v6Req.RemoteAddr = "10.0.0.5:8080"
	v6Req.Header.Set("X-Forwarded-For", "2001:db8:abcd:1234:5678::99")
	if got := v6Ext(v6Req); got != "2001:db8:abcd:1234::/64" {
		t.Errorf("expected IPv6 /64 prefix, got %q", got)
	}

	// IPv4 remains unmasked when IPv6PrefixBits is set
	v4Req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	v4Req.RemoteAddr = "10.0.0.5:8080"
	v4Req.Header.Set("X-Forwarded-For", "198.51.100.42")
	if got := v6Ext(v4Req); got != "198.51.100.42" {
		t.Errorf("expected unmasked IPv4, got %q", got)
	}

	// KeyByIPv6Prefix helper
	masked := KeyByIPv6Prefix(64, KeyByIP)
	directV6 := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	directV6.RemoteAddr = "[2001:db8:1111:2222::abcd]:9000"
	if got := masked(directV6); got != "2001:db8:1111:2222::/64" {
		t.Errorf("KeyByIPv6Prefix(64) got %q, want 2001:db8:1111:2222::/64", got)
	}

	// Invalid IPv6PrefixBits rejected
	if _, err := NewTrustedIPExtractor(TrustedIPConfig{IPv6PrefixBits: 129}); err == nil {
		t.Errorf("expected error for IPv6PrefixBits > 128")
	}

	// IPv4-mapped IPv6 address must unmap before masking (must NOT collapse into ::/64)
	mappedReq := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	mappedReq.RemoteAddr = "10.0.0.5:8080"
	mappedReq.Header.Set("X-Forwarded-For", "::ffff:192.0.2.1")
	if got := v6Ext(mappedReq); got != "192.0.2.1" {
		t.Errorf("expected IPv4-mapped IPv6 to unmap to 192.0.2.1, got %q", got)
	}
	if got := MaskIPv6("::ffff:192.0.2.1", 64); got != "192.0.2.1" {
		t.Errorf("MaskIPv6(::ffff:192.0.2.1, 64) got %q, want 192.0.2.1", got)
	}

	// Multiple X-Forwarded-For header lines joined safely (multi-header smuggling resistance)
	multiHdr := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	multiHdr.RemoteAddr = "10.0.0.5:8080"
	multiHdr.Header.Add("X-Forwarded-For", "9.9.9.9")
	multiHdr.Header.Add("X-Forwarded-For", "198.51.100.77, 10.0.0.9")
	if got := ext(multiHdr); got != "198.51.100.77" {
		t.Errorf("multi-header XFF got %q, want 198.51.100.77", got)
	}
}

func FuzzKeyExtractor(f *testing.F) {
	f.Add("192.168.1.1:8080", "203.0.113.1, 10.0.0.2", "198.51.100.1", 64)
	f.Add("[2001:db8:abcd:1234::1]:443", "not-an-ip, ::ffff:10.0.0.1", "", 64)
	f.Add("::ffff:1.2.3.4", "192.0.2.1, ::ffff:1.2.3.4", "tenant:{42}", 64)
	f.Add("}/{", "{bad}", "", 0)
	f.Add("", "", "", 0)
	f.Add("invalid", ",,,", "2001:db8::1", 128)

	cidrExt, err := NewTrustedIPExtractor(TrustedIPConfig{
		TrustedProxies: []string{"10.0.0.0/8", "127.0.0.1"},
		IPv6PrefixBits: 64,
	})
	if err != nil {
		f.Fatal(err)
	}
	hopsExt := KeyByTrustedHops(1)

	f.Fuzz(func(t *testing.T, remoteAddr, xff, xri string, prefixBits int) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if xri != "" {
			req.Header.Set("X-Real-IP", xri)
		}
		_ = KeyByIP(req)
		_ = KeyByExactIP(req)
		_ = cidrExt(req)
		_ = hopsExt(req)
		_ = MaskIPv6(remoteAddr, prefixBits)
	})
}
