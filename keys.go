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

// KeyByIP extracts the direct client TCP IP address (RemoteAddr with port stripped).
// To prevent X-Forwarded-For / X-Real-IP spoofing, forwarding headers are NOT trusted
// by default. When running behind a reverse proxy, use NewTrustedIPExtractor with
// explicit TrustedProxies / TrustedProxyPrefixes or KeyByTrustedHops.
func KeyByIP(r *http.Request) string {
	return KeyByRealIP(r)
}

// KeyByHeader returns a KeyExtractor that uses a specific header value.
func KeyByHeader(header string) KeyExtractor {
	return func(r *http.Request) string {
		return r.Header.Get(header)
	}
}

// KeyByEndpoint extracts the HTTP method and raw request path as the rate limit key.
// Note: raw URL paths containing dynamic IDs (e.g., /users/123) cause unbounded key cardinality;
// prefer router route templates (such as Echo's c.Path() or Chi's RouteContext) for parameterized routes.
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
	// When specified (or when TrustedProxyPrefixes is non-empty), forwarding headers are ignored unless
	// RemoteAddr belongs to one of these prefixes, and X-Forwarded-For is scanned from right to left to
	// find the first untrusted client IP.
	TrustedProxies []string

	// TrustedProxyPrefixes lists pre-parsed proxy prefixes permitted to set forwarding headers.
	TrustedProxyPrefixes []netip.Prefix

	// TrustedHops is used when no trusted proxy prefixes are configured: selects the IP TrustedHops
	// positions from the right of X-Forwarded-For (e.g., 1 behind a single PaaS reverse proxy such as
	// Render or Cloudflare), preventing attackers from spoofing leftmost X-Forwarded-For values.
	TrustedHops int

	// IPv6PrefixBits optionally masks IPv6 addresses to the given CIDR prefix length (e.g., 64)
	// to prevent attackers from bypassing limits by rotating addresses within an IPv6 /64 allocation.
	// Zero disables masking (exact IP address). IPv4 addresses are never masked.
	IPv6PrefixBits int
}

// NewTrustedIPExtractor constructs a spoof-resistant client IP KeyExtractor.
func NewTrustedIPExtractor(cfg TrustedIPConfig) (KeyExtractor, error) {
	if cfg.IPv6PrefixBits < 0 || cfg.IPv6PrefixBits > 128 {
		return nil, fmt.Errorf("invalid IPv6PrefixBits %d: must be between 0 and 128", cfg.IPv6PrefixBits)
	}

	prefixes, err := parseTrustedPrefixes(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	if len(cfg.TrustedProxyPrefixes) > 0 {
		if prefixes == nil {
			prefixes = make([]netip.Prefix, 0, len(cfg.TrustedProxyPrefixes))
		}
		for _, pfx := range cfg.TrustedProxyPrefixes {
			if pfx.IsValid() {
				prefixes = append(prefixes, pfx.Masked())
			}
		}
	}

	hops := cfg.TrustedHops
	ipv6Bits := cfg.IPv6PrefixBits
	return func(r *http.Request) string {
		rawPeer := KeyByRealIP(r)
		peer := parseAddrString(rawPeer)

		// Explicit CIDR mode: only trust forwarding headers when direct TCP peer is trusted.
		if len(prefixes) > 0 {
			if !peer.IsValid() || !isTrustedPrefix(peer, prefixes) {
				if peer.IsValid() {
					return formatAddr(peer, ipv6Bits)
				}
				return rawPeer
			}

			if xff := joinXFFHeaders(r); xff != "" {
				ips := parseXFFAddrs(xff)
				for i := len(ips) - 1; i >= 0; i-- {
					if !isTrustedPrefix(ips[i], prefixes) {
						return formatAddr(ips[i], ipv6Bits)
					}
				}
				if len(ips) > 0 {
					return formatAddr(ips[0], ipv6Bits)
				}
			}

			if xri := r.Header.Get("X-Real-IP"); xri != "" {
				if addr := parseAddrString(xri); addr.IsValid() && !isTrustedPrefix(addr, prefixes) {
					return formatAddr(addr, ipv6Bits)
				}
			}

			return formatAddr(peer, ipv6Bits)
		}

		// Hop-count mode (e.g., managed edge proxies with dynamic proxy IPs):
		// Walk XFF from the right and skip `hops` reverse-proxy appends.
		if hops > 0 {
			if xff := joinXFFHeaders(r); xff != "" {
				ips := parseXFFAddrs(xff)
				if len(ips) > 0 {
					idx := len(ips) - hops
					if idx < 0 {
						idx = 0
					}
					return formatAddr(ips[idx], ipv6Bits)
				}
			}
			if xri := r.Header.Get("X-Real-IP"); xri != "" {
				if addr := parseAddrString(xri); addr.IsValid() {
					return formatAddr(addr, ipv6Bits)
				}
			}
		}

		if peer.IsValid() {
			return formatAddr(peer, ipv6Bits)
		}
		return rawPeer
	}, nil
}

// MaskIPv6 masks an IPv6 address string to prefixBits (e.g., 64 -> "2001:db8:1:2::/64").
// IPv4 addresses, invalid IP strings, and out-of-range prefixBits are returned unchanged.
func MaskIPv6(raw string, prefixBits int) string {
	if prefixBits <= 0 || prefixBits > 128 {
		return raw
	}
	addr := parseAddrString(raw)
	if !addr.IsValid() {
		return raw
	}
	return formatAddr(addr, prefixBits)
}

// KeyByIPv6Prefix wraps a KeyExtractor so any extracted IPv6 address is masked to prefixBits
// (e.g., 64). If base is nil, KeyByIP is used.
func KeyByIPv6Prefix(prefixBits int, base KeyExtractor) KeyExtractor {
	if base == nil {
		base = KeyByIP
	}
	if prefixBits <= 0 || prefixBits > 128 {
		return base
	}
	return func(r *http.Request) string {
		return MaskIPv6(base(r), prefixBits)
	}
}

func formatAddr(addr netip.Addr, ipv6Bits int) string {
	addr = addr.Unmap()
	if ipv6Bits > 0 && ipv6Bits <= 128 && addr.Is6() {
		if pfx, err := addr.Prefix(ipv6Bits); err == nil {
			return pfx.Masked().String()
		}
	}
	return addr.String()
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

// joinXFFHeaders joins all X-Forwarded-For header lines with commas to resist
// multi-header smuggling when proxies append new header lines instead of combining them.
func joinXFFHeaders(r *http.Request) string {
	vals := r.Header.Values("X-Forwarded-For")
	switch len(vals) {
	case 0:
		return ""
	case 1:
		return vals[0]
	default:
		return strings.Join(vals, ",")
	}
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
