package rateshield

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// KeyExtractor extracts a rate limit key from an HTTP request.
type KeyExtractor func(r *http.Request) string

// KeyByIP extracts the client IP address as the rate limit key.
func KeyByIP(r *http.Request) string {
	// Check X-Forwarded-For header first (for proxied requests)
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		// Take the first IP in the chain
		if idx := strings.Index(xff, ","); idx != -1 {
			return strings.TrimSpace(xff[:idx])
		}
		return strings.TrimSpace(xff)
	}

	// Check X-Real-IP header
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return strings.TrimSpace(xri)
	}

	// Fall back to RemoteAddr
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// KeyByHeader returns a KeyExtractor that uses a specific header value.
func KeyByHeader(header string) KeyExtractor {
	return func(r *http.Request) string {
		return r.Header.Get(header)
	}
}

// KeyByEndpoint extracts the HTTP method and path as the rate limit key.
func KeyByEndpoint(r *http.Request) string {
	return r.Method + ":" + r.URL.Path
}

// KeyByIPAndEndpoint combines IP and endpoint for the rate limit key.
func KeyByIPAndEndpoint(r *http.Request) string {
	return KeyByIP(r) + ":" + KeyByEndpoint(r)
}

// KeyByUserID returns a KeyExtractor that uses a user ID from a header.
func KeyByUserID(header string) KeyExtractor {
	return func(r *http.Request) string {
		userID := r.Header.Get(header)
		if userID == "" {
			return KeyByIP(r) // Fallback to IP if no user ID
		}
		return "user:" + userID
	}
}

// KeyByUserAndEndpoint returns a KeyExtractor combining user ID and endpoint.
func KeyByUserAndEndpoint(userHeader string) KeyExtractor {
	return func(r *http.Request) string {
		userID := r.Header.Get(userHeader)
		if userID == "" {
			userID = KeyByIP(r)
		}
		return userID + ":" + r.Method + ":" + r.URL.Path
	}
}

// KeyByRealIP extracts the rate limit key from the direct TCP connection IP (RemoteAddr).
// Use this when your reverse proxy is NOT configured to strip/rewrite X-Forwarded-For,
// or when you want to rate-limit by the actual connecting network address to prevent IP spoofing.
func KeyByRealIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// TrustedIPConfig configures reverse-proxy-safe client IP extraction.
type TrustedIPConfig struct {
	// TrustedProxies lists proxy CIDRs or single IP addresses permitted to set X-Forwarded-For / X-Real-IP.
	// When specified, forwarding headers are ignored unless RemoteAddr belongs to one of these prefixes,
	// and X-Forwarded-For is scanned from right to left to find the first untrusted client IP.
	TrustedProxies []string

	// TrustedHops is used when TrustedProxies is empty: selects the IP TrustedHops positions from the right
	// of X-Forwarded-For (e.g., 1 behind a single PaaS reverse proxy such as Render or Cloudflare),
	// preventing attackers from spoofing leftmost X-Forwarded-For values.
	TrustedHops int
}

// NewTrustedIPExtractor constructs a spoof-resistant client IP KeyExtractor.
func NewTrustedIPExtractor(cfg TrustedIPConfig) (KeyExtractor, error) {
	prefixes, err := parseTrustedPrefixes(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}

	hops := cfg.TrustedHops
	return func(r *http.Request) string {
		peer := parseAddrString(KeyByRealIP(r))

		// Explicit CIDR mode: only trust forwarding headers when direct TCP peer is trusted.
		if len(prefixes) > 0 {
			if !peer.IsValid() || !isTrustedPrefix(peer, prefixes) {
				if peer.IsValid() {
					return peer.String()
				}
				return KeyByRealIP(r)
			}

			if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
				ips := parseXFFAddrs(xff)
				for i := len(ips) - 1; i >= 0; i-- {
					if !isTrustedPrefix(ips[i], prefixes) {
						return ips[i].String()
					}
				}
				if len(ips) > 0 {
					return ips[0].String()
				}
			}

			if xri := r.Header.Get("X-Real-IP"); xri != "" {
				if addr := parseAddrString(xri); addr.IsValid() && !isTrustedPrefix(addr, prefixes) {
					return addr.String()
				}
			}

			return peer.String()
		}

		// Hop-count mode (e.g., managed edge proxies with dynamic proxy IPs):
		// Walk XFF from the right and skip `hops` reverse-proxy appends.
		if hops > 0 {
			if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
				ips := parseXFFAddrs(xff)
				if len(ips) > 0 {
					idx := len(ips) - hops
					if idx < 0 {
						idx = 0
					}
					return ips[idx].String()
				}
			}
			if xri := r.Header.Get("X-Real-IP"); xri != "" {
				if addr := parseAddrString(xri); addr.IsValid() {
					return addr.String()
				}
			}
		}

		if peer.IsValid() {
			return peer.String()
		}
		return KeyByRealIP(r)
	}, nil
}

// KeyByTrustedHops extracts the real client IP assuming `hops` managed reverse proxies in front of the app
// (e.g., 1 behind Render/Cloudflare). Invalid or non-positive hops fall back to direct RemoteAddr.
func KeyByTrustedHops(hops int) KeyExtractor {
	ext, err := NewTrustedIPExtractor(TrustedIPConfig{TrustedHops: hops})
	if err != nil {
		return KeyByRealIP
	}
	return ext
}

func parseTrustedPrefixes(entries []string) ([]netip.Prefix, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	prefixes := make([]netip.Prefix, 0, len(entries))
	for _, raw := range entries {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			pfx, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q: %w", raw, err)
			}
			prefixes = append(prefixes, pfx.Masked())
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy IP %q: %w", raw, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func parseAddrString(raw string) netip.Addr {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Addr{}
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap()
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.Unmap()
		}
	}
	return netip.Addr{}
}

func parseXFFAddrs(header string) []netip.Addr {
	parts := strings.Split(header, ",")
	addrs := make([]netip.Addr, 0, len(parts))
	for _, p := range parts {
		if addr := parseAddrString(p); addr.IsValid() {
			addrs = append(addrs, addr)
		}
	}
	return addrs
}

func isTrustedPrefix(addr netip.Addr, prefixes []netip.Prefix) bool {
	if !addr.IsValid() {
		return false
	}
	unmapped := addr.Unmap()
	for _, pfx := range prefixes {
		if pfx.Contains(unmapped) {
			return true
		}
	}
	return false
}
