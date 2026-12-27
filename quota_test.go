package rateshield

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A header value must not match the key of a client that is limited by IP, or the header's sender could
// use up that client's limit.
func TestHeaderKeys_CannotMatchAnIP(t *testing.T) {
	const victim = "203.0.113.8"
	request := func(remoteAddr, header string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = remoteAddr
		if header != "" {
			r.Header.Set("X-Key", header)
		}
		return r
	}
	victimKey := KeyByIP(request(victim+":1", ""))
	for name, extract := range map[string]KeyExtractor{
		"KeyByHeader":   KeyByHeader("X-Key"),
		"KeyByUserID":   KeyByUserID("X-Key"),
		"KeyByUserIDOr": KeyByUserIDOr("X-Key", KeyByIP),
	} {
		if got := extract(request("198.51.100.1:1", victim)); got == victimKey {
			t.Errorf("%s: a header value of %q gives the victim's key %q", name, victim, got)
		}
	}
	if got := KeyByHeader("X-Key")(request(victim+":1", "")); got != "" {
		t.Errorf("KeyByHeader without the header = %q, want an empty key", got)
	}
}

func TestKeyByIPv6Prefix_MasksAddressesFromHeaders(t *testing.T) {
	extract := KeyByIPv6Prefix(48, KeyByHeader("CF-Connecting-IP"))
	for value, want := range map[string]string{
		"2001:db8:1:2::3": "header:2001:db8:1::/48",
		"203.0.113.8":     "header:203.0.113.8",
		"not-an-ip":       "header:not-an-ip",
		"":                "",
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Header.Set("CF-Connecting-IP", value)
		if got := extract(r); got != want {
			t.Errorf("%q: key %q, want %q", value, got, want)
		}
	}
}

// Behind a proxy, users without an ID must be limited by their own address, not the proxy's.
func TestKeyByUserIDOr(t *testing.T) {
	clientIP, err := NewTrustedIPExtractor(TrustedIPConfig{TrustedProxies: []string{"10.0.0.0/8"}})
	if err != nil {
		t.Fatal(err)
	}
	extract := KeyByUserIDOr("X-User-ID", clientIP)
	key := func(user, client string) string {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.RemoteAddr = "10.0.0.1:1"
		r.Header.Set("X-Forwarded-For", client)
		if user != "" {
			r.Header.Set("X-User-ID", user)
		}
		return extract(r)
	}
	for _, tt := range []struct{ user, client, want string }{
		{"", "203.0.113.8", "203.0.113.8"},
		{"", "203.0.113.9", "203.0.113.9"},
		{"ann", "203.0.113.8", "user:ann"},
	} {
		if got := key(tt.user, tt.client); got != tt.want {
			t.Errorf("user %q from %s: key %q, want %q", tt.user, tt.client, got, tt.want)
		}
	}

	// NewTrustedIPExtractor returns nil with its error. Using KeyByIP instead would bring the problem back.
	defer func() {
		if recover() == nil {
			t.Error("a nil fallback was accepted")
		}
	}()
	KeyByUserIDOr("X-User-ID", nil)
}
