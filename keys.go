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

// ipv6ClientBits is the subnet size usually assigned to a single IPv6 customer.
const ipv6ClientBits = 64

// KeyByIP extracts the direct client TCP IP address (RemoteAddr with port stripped).
// IPv6 addresses are grouped by /64 (e.g., "2001:db8:1:2::/64"), because one client normally
// controls a whole /64 and could otherwise evade limits by changing address. Use KeyByExactIP
// for exact addresses, or KeyByIPv6Prefix for another prefix length.
// To prevent X-Forwarded-For / X-Real-IP spoofing, forwarding headers are NOT trusted
// by default. When running behind a reverse proxy, use NewTrustedIPExtractor with
// explicit TrustedProxies / TrustedProxyPrefixes or KeyByTrustedHops.
func KeyByIP(r *http.Request) string {
	ip := KeyByExactIP(r)
	if strings.IndexByte(ip, ':') < 0 {
		return ip // not IPv6
	}
	return MaskIPv6(ip, ipv6ClientBits)
}

// headerKeyPrefix keeps header values apart from IP addresses, which are the keys of requests without the header.
const headerKeyPrefix = "header:"

// KeyByHeader returns a KeyExtractor that uses a specific header value, as "header:<value>". The middleware
// limits requests without the header by client IP. Validate the header's value before the rate limiter:
// a client that can send arbitrary values gets a fresh quota for each one.
func KeyByHeader(header string) KeyExtractor {
	return func(r *http.Request) string {
		value := r.Header.Get(header)
		if value == "" {
			return ""
		}
		return headerKeyPrefix + value
	}
}

// KeyByEndpoint extracts the HTTP method and raw request path as the rate limit key.
// HEAD counts as GET, because GET routes usually answer both. Methods that net/http has no constant for,
// such as WebDAV's PROPFIND, share the method "OTHER", so clients can't get a new limit by making one up.
// Routes that accept every method still allow the limit once per method.
// Note: raw URL paths containing dynamic IDs (e.g., /users/123) cause unbounded key cardinality;
// prefer router route templates (such as Echo's c.Path() or Chi's RouteContext) for parameterized routes.
func KeyByEndpoint(r *http.Request) string {
	return keyMethod(r.Method) + ":" + r.URL.Path
}

func keyMethod(method string) string {
	switch method {
	case http.MethodHead:
		return http.MethodGet
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
		http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	default:
		return "OTHER"
	}
}

// KeyByIPAndEndpoint combines IP and endpoint for the rate limit key.
func KeyByIPAndEndpoint(r *http.Request) string {
	return KeyByIP(r) + ":" + KeyByEndpoint(r)
}

// KeyByUserID returns a KeyExtractor that uses a user ID from a header, as "user:<id>", or KeyByIP for requests
// without one. Behind a reverse proxy, use KeyByUserIDOr: KeyByIP is the proxy's address there, so all
// requests without a user ID would share one limit.
func KeyByUserID(header string) KeyExtractor {
	return KeyByUserIDOr(header, KeyByIP)
}

// KeyByUserIDOr is like KeyByUserID, but uses fallback for requests without a user ID, such as an extractor
// from NewTrustedIPExtractor. It panics if fallback is nil; check the error from creating it.
func KeyByUserIDOr(header string, fallback KeyExtractor) KeyExtractor {
	if fallback == nil {
		panic("rateshield: KeyByUserIDOr requires a non-nil fallback; check the error from creating it")
	}
	return func(r *http.Request) string {
		userID := r.Header.Get(header)
		if userID == "" {
			return fallback(r)
		}
		return "user:" + userID
	}
}

// KeyByUserAndEndpoint returns a KeyExtractor combining user ID (as "user:<id>") and endpoint,
// falling back to the client IP when the header is absent. Behind a reverse proxy, combine KeyByUserIDOr
// and KeyByEndpoint in your own KeyExtractor instead, for the reason given at KeyByUserID.
func KeyByUserAndEndpoint(userHeader string) KeyExtractor {
	byUser := KeyByUserID(userHeader)
	return func(r *http.Request) string {
		return byUser(r) + ":" + KeyByEndpoint(r)
	}
}

// KeyByExactIP extracts the direct client TCP IP address like KeyByIP, but keeps exact IPv6 addresses
// instead of grouping them by /64. It ignores X-Forwarded-For and X-Real-IP.
func KeyByExactIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// TrustedIPConfig configures reverse-proxy-safe client IP extraction. Set either the trusted
// proxies (TrustedProxies, TrustedProxyPrefixes) or TrustedHops, not both.
type TrustedIPConfig struct {
	// TrustedProxies lists proxy CIDRs or single IP addresses permitted to set X-Forwarded-For / X-Real-IP.
	// When specified (or when TrustedProxyPrefixes is non-empty), forwarding headers are ignored unless
	// RemoteAddr belongs to one of these prefixes, and X-Forwarded-For is scanned from right to left to
	// find the first untrusted client IP. If the scan reaches an entry that isn't an IP address, such as
	// "unknown", the key is RemoteAddr, since the client may have written everything before that entry.
	TrustedProxies []string

	// TrustedProxyPrefixes lists pre-parsed proxy prefixes permitted to set forwarding headers.
	TrustedProxyPrefixes []netip.Prefix

	// TrustedHops is the alternative to listing trusted proxies: selects the IP TrustedHops
	// positions from the right of X-Forwarded-For (e.g., 1 behind a single PaaS reverse proxy such as
	// Render or Cloudflare), preventing attackers from spoofing leftmost X-Forwarded-For values.
	// If that entry isn't an IP address, the key is RemoteAddr.
	TrustedHops int

	// IPv6PrefixBits is the prefix length IPv6 clients are grouped by (default: 64), because one client
	// normally controls a whole /64 and could otherwise evade limits by changing address.
	// Use 128 for exact addresses. IPv4 addresses are never masked.
	IPv6PrefixBits int
}

// NewTrustedIPExtractor constructs a spoof-resistant client IP KeyExtractor.
// It returns ErrInvalidConfig if cfg trusts nothing, is contradictory, or contains invalid values.
func NewTrustedIPExtractor(cfg TrustedIPConfig) (KeyExtractor, error) {
	if cfg.IPv6PrefixBits < 0 || cfg.IPv6PrefixBits > 128 {
		return nil, fmt.Errorf("%w: IPv6PrefixBits %d must be between 0 and 128", ErrInvalidConfig, cfg.IPv6PrefixBits)
	}

	prefixes, err := parseTrustedPrefixes(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	for i, pfx := range cfg.TrustedProxyPrefixes {
		if !pfx.IsValid() {
			return nil, fmt.Errorf("%w: TrustedProxyPrefixes[%d] is not a valid prefix", ErrInvalidConfig, i)
		}
		prefixes = append(prefixes, pfx.Masked())
	}

	hops := cfg.TrustedHops
	switch {
	case hops < 0:
		return nil, fmt.Errorf("%w: TrustedHops %d must not be negative", ErrInvalidConfig, hops)
	case hops == 0 && len(prefixes) == 0:
		return nil, fmt.Errorf("%w: set TrustedProxies, TrustedProxyPrefixes or TrustedHops; "+
			"without a proxy, use KeyByIP or KeyByIPv6Prefix", ErrInvalidConfig)
	case hops > 0 && len(prefixes) > 0:
		return nil, fmt.Errorf("%w: TrustedHops cannot be combined with trusted proxies", ErrInvalidConfig)
	}

	ipv6Bits := cfg.IPv6PrefixBits
	if ipv6Bits == 0 {
		ipv6Bits = ipv6ClientBits
	}
	return func(r *http.Request) string {
		rawPeer := KeyByExactIP(r)
		peer := parseAddrString(rawPeer)

		// Explicit CIDR mode: only trust forwarding headers when direct TCP peer is trusted.
		if len(prefixes) > 0 {
			if !peer.IsValid() || !isTrustedPrefix(peer, prefixes) {
				if peer.IsValid() {
					return formatAddr(peer, ipv6Bits)
				}
				return rawPeer
			}

			if ips := parseXFFAddrs(joinXFFHeaders(r)); len(ips) > 0 {
				for i := len(ips) - 1; i >= 0; i-- {
					if !ips[i].IsValid() {
						return formatAddr(peer, ipv6Bits)
					}
					if !isTrustedPrefix(ips[i], prefixes) {
						return formatAddr(ips[i], ipv6Bits)
					}
				}
				return formatAddr(ips[0], ipv6Bits)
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
			if ips := parseXFFAddrs(joinXFFHeaders(r)); len(ips) > 0 {
				if ip := ips[max(len(ips)-hops, 0)]; ip.IsValid() {
					return formatAddr(ip, ipv6Bits)
				}
			} else if xri := r.Header.Get("X-Real-IP"); xri != "" {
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
// IPv6 prefixes, as returned by KeyByIP, are widened to prefixBits if they are narrower.
// IPv4 addresses, invalid IP strings, and out-of-range prefixBits are returned unchanged.
func MaskIPv6(raw string, prefixBits int) string {
	if prefixBits <= 0 || prefixBits > 128 {
		return raw
	}
	if strings.IndexByte(raw, '/') >= 0 {
		pfx, err := netip.ParsePrefix(raw)
		if err != nil || !pfx.Addr().Is6() || pfx.Bits() <= prefixBits {
			return raw
		}
		return formatAddr(pfx.Addr(), prefixBits)
	}
	addr := parseAddrString(raw)
	if !addr.IsValid() {
		return raw
	}
	return formatAddr(addr, prefixBits)
}

// KeyByIPv6Prefix wraps a KeyExtractor so any extracted IPv6 address is masked to prefixBits
// (e.g., 48), including addresses from KeyByHeader. If base is nil, the exact direct client address
// (KeyByExactIP) is masked.
func KeyByIPv6Prefix(prefixBits int, base KeyExtractor) KeyExtractor {
	if base == nil {
		base = KeyByExactIP
	}
	if prefixBits <= 0 || prefixBits > 128 {
		return base
	}
	return func(r *http.Request) string {
		key := base(r)
		if addr, ok := strings.CutPrefix(key, headerKeyPrefix); ok {
			return headerKeyPrefix + MaskIPv6(addr, prefixBits)
		}
		return MaskIPv6(key, prefixBits)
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
// (e.g., 1 behind Render/Cloudflare). IPv6 clients are grouped by /64, as in KeyByIP.
// Non-positive hops fall back to KeyByIP.
func KeyByTrustedHops(hops int) KeyExtractor {
	ext, err := NewTrustedIPExtractor(TrustedIPConfig{TrustedHops: hops})
	if err != nil {
		return KeyByIP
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
				return nil, fmt.Errorf("%w: trusted proxy CIDR %q: %w", ErrInvalidConfig, raw, err)
			}
			prefixes = append(prefixes, pfx.Masked())
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("%w: trusted proxy IP %q: %w", ErrInvalidConfig, raw, err)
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

// parseXFFAddrs returns the address of every non-empty entry, which is invalid if the entry isn't an IP.
func parseXFFAddrs(header string) []netip.Addr {
	parts := strings.Split(header, ",")
	addrs := make([]netip.Addr, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			addrs = append(addrs, parseAddrString(p))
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
