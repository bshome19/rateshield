package algorithms

import (
	"testing"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
)

// The old names must keep working until v1.0.0. The limiters are tested in the rateshield package.
func TestDeprecatedConstructors(t *testing.T) {
	mem := store.NewMemory()
	defer func() { _ = mem.Close() }()

	constructors := map[string]func(limit int64) (rateshield.Limiter, error){
		"NewTokenBucket": func(limit int64) (rateshield.Limiter, error) {
			return NewTokenBucket(TokenBucketConfig{Rate: 0.0001, Capacity: limit, Store: mem})
		},
		"NewFixedWindow": func(limit int64) (rateshield.Limiter, error) {
			return NewFixedWindow(FixedWindowConfig{Limit: limit, Window: 24 * time.Hour, Store: mem})
		},
		"NewSlidingWindow": func(limit int64) (rateshield.Limiter, error) {
			return NewSlidingWindow(SlidingWindowConfig{Limit: limit, Window: 24 * time.Hour, Store: mem})
		},
		"NewSlidingWindowCounter": func(limit int64) (rateshield.Limiter, error) {
			return NewSlidingWindowCounter(SlidingWindowCounterConfig{Limit: limit, Window: 24 * time.Hour, Store: mem})
		},
	}
	for name, construct := range constructors {
		t.Run(name, func(t *testing.T) {
			if _, err := construct(0); err == nil {
				t.Error("a zero limit was accepted")
			}
			lim, err := construct(1)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []bool{true, false} {
				if res, err := lim.Allow(t.Context(), "user"); err != nil || res.Allowed != want {
					t.Fatalf("res=%+v err=%v, want allowed=%v", res, err, want)
				}
			}
		})
	}
}
