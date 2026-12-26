package rateshield

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

//nolint:staticcheck // the old names must keep working until v1.0.0
func TestDeprecatedNames(t *testing.T) {
	mem := store.NewMemory()
	defer func() { _ = mem.Close() }()
	old, err := NewSlidingWindow(SlidingWindowConfig{Limit: 1, Window: time.Hour, Store: mem})
	if err != nil {
		t.Fatalf("NewSlidingWindow: %v", err)
	}
	var _ *SlidingWindow = old
	built, err := New(WithAlgorithm(SlidingWindowAlgorithm), WithLimit(1), WithStore(mem))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := built.(*SlidingWindowLog); !ok {
		t.Errorf("SlidingWindowAlgorithm built a %T", built)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.RemoteAddr = "[2001:db8::1]:1234"
	if got := KeyByRealIP(r); got != "2001:db8::1" {
		t.Errorf("KeyByRealIP = %q, want the exact address", got)
	}
}
