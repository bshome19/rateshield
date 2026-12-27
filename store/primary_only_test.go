package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

var errDown = errors.New("primary down")

// switchStore is a memory store that can be made to fail, and counts the calls it receives.
type switchStore struct {
	Store
	down  bool
	calls int
}

func (s *switchStore) call() error {
	s.calls++
	if s.down {
		return errDown
	}
	return nil
}

func (s *switchStore) Reset(ctx context.Context, key string) error {
	if err := s.call(); err != nil {
		return err
	}
	return s.Store.Reset(ctx, key)
}

func (s *switchStore) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	if err := s.call(); err != nil {
		return EvalResult{}, err
	}
	return s.Store.AllowTokenBucket(ctx, req)
}

func (s *switchStore) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	if err := s.call(); err != nil {
		return EvalResult{}, err
	}
	return s.Store.AllowFixedWindow(ctx, req)
}

func (s *switchStore) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	if err := s.call(); err != nil {
		return EvalResult{}, err
	}
	return s.Store.AllowSlidingWindowCounter(ctx, req)
}

func (s *switchStore) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
	if err := s.call(); err != nil {
		return EvalResult{}, err
	}
	return s.Store.AllowSlidingWindowLog(ctx, req)
}

// allowMethods calls each Allow method with a limit of 2.
var allowMethods = map[string]func(s Store, ctx context.Context, cost int64) (EvalResult, error){
	"token bucket": func(s Store, ctx context.Context, cost int64) (EvalResult, error) {
		return s.AllowTokenBucket(ctx, TokenBucketRequest{Key: "k", Rate: 0.001, Capacity: 2, Cost: cost, TTL: time.Hour})
	},
	"fixed window": func(s Store, ctx context.Context, cost int64) (EvalResult, error) {
		return s.AllowFixedWindow(ctx, WindowRequest{Key: "k", Limit: 2, Window: time.Hour, Cost: cost, TTL: time.Hour})
	},
	"sliding window counter": func(s Store, ctx context.Context, cost int64) (EvalResult, error) {
		return s.AllowSlidingWindowCounter(ctx, WindowRequest{Key: "k", Limit: 2, Window: time.Hour, Cost: cost, TTL: time.Hour})
	},
	"sliding window log": func(s Store, ctx context.Context, cost int64) (EvalResult, error) {
		return s.AllowSlidingWindowLog(ctx, WindowRequest{Key: "k", Limit: 2, Window: time.Hour, Cost: cost, TTL: time.Hour})
	},
}

func newSwitched(t *testing.T, cfg FallbackConfig) (fs *FallbackStore, primary, secondary *switchStore) {
	t.Helper()
	primary = &switchStore{Store: NewMemory()}
	secondary = &switchStore{Store: NewMemory()}
	cfg.Primary, cfg.Secondary = primary, secondary
	fs = mustFallback(t, cfg)
	t.Cleanup(func() { _ = fs.Close() })
	return fs, primary, secondary
}

func TestPrimaryOnly_NeverUsesSecondary(t *testing.T) {
	for name, allow := range allowMethods {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			primaryErrors := 0
			fs, primary, secondary := newSwitched(t, FallbackConfig{
				FailureThreshold: 2,
				Cooldown:         time.Hour,
				OnPrimaryError:   func(context.Context, error) { primaryErrors++ },
				OnFallback:       func(context.Context, string, error) { t.Error("OnFallback called") },
			})
			s := fs.PrimaryOnly()

			for i, want := range []bool{true, true, false} {
				if res, err := allow(s, ctx, 1); err != nil || res.Allowed != want {
					t.Fatalf("request %d: allowed=%v err=%v, want allowed=%v", i+1, res.Allowed, err, want)
				}
			}

			primary.down = true
			for i, want := range []error{errDown, errDown, ErrCircuitOpen} {
				if res, err := allow(s, ctx, 1); !errors.Is(err, want) || res.Allowed {
					t.Fatalf("request %d while down: allowed=%v err=%v, want err %v", i+1, res.Allowed, err, want)
				}
			}
			if primary.calls != 5 {
				t.Errorf("primary got %d calls, want 5: an open breaker must skip it", primary.calls)
			}
			if primaryErrors != 2 {
				t.Errorf("OnPrimaryError called %d times, want 2", primaryErrors)
			}
			if secondary.calls != 0 {
				t.Errorf("secondary got %d calls, want 0", secondary.calls)
			}
		})
	}
}

func TestPrimaryOnly_CallerMistakesDoNotTripBreaker(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, allow := range allowMethods {
		t.Run(name, func(t *testing.T) {
			fs, primary, _ := newSwitched(t, FallbackConfig{FailureThreshold: 1})
			s := fs.PrimaryOnly()
			if _, err := allow(s, context.Background(), 0); !errors.Is(err, ErrInvalidCost) {
				t.Errorf("cost 0: err = %v, want ErrInvalidCost", err)
			}
			if _, err := allow(s, canceled, 1); !errors.Is(err, context.Canceled) {
				t.Errorf("canceled: err = %v, want context.Canceled", err)
			}
			if err := s.Reset(canceled, "k"); !errors.Is(err, context.Canceled) {
				t.Errorf("canceled Reset: err = %v, want context.Canceled", err)
			}
			if primary.calls != 0 || fs.BreakerState() != CircuitClosed {
				t.Errorf("primary calls = %d, breaker = %v; want 0 and CLOSED", primary.calls, fs.BreakerState())
			}
		})
	}
}

// Failures seen by either store open the breaker for both, and either can close it again.
func TestPrimaryOnly_SharesBreaker(t *testing.T) {
	ctx := context.Background()
	fs, primary, _ := newSwitched(t, FallbackConfig{FailureThreshold: 2, SuccessThreshold: 2, Cooldown: 300 * time.Millisecond})
	s := fs.PrimaryOnly()
	allow := allowMethods["fixed window"]

	primary.down = true
	if _, err := allow(fs, ctx, 1); err != nil {
		t.Fatalf("fallback store: %v", err)
	}
	if _, err := allow(s, ctx, 1); !errors.Is(err, errDown) {
		t.Fatalf("err = %v, want the primary's error", err)
	}
	if _, err := allow(s, ctx, 1); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("err = %v, want ErrCircuitOpen after one failure from each store", err)
	}
	if res, err := allow(fs, ctx, 1); err != nil || !res.Allowed {
		t.Fatalf("fallback store while open: allowed=%v err=%v", res.Allowed, err)
	}

	primary.down = false
	time.Sleep(320 * time.Millisecond)
	for i := range 2 {
		if res, err := allow(s, ctx, 1); err != nil || !res.Allowed {
			t.Fatalf("probe %d: allowed=%v err=%v", i+1, res.Allowed, err)
		}
	}
	if got := fs.BreakerState(); got != CircuitClosed {
		t.Errorf("breaker = %v after two successful probes, want CLOSED", got)
	}
}

func TestPrimaryOnly_Reset(t *testing.T) {
	ctx := context.Background()
	fs, primary, secondary := newSwitched(t, FallbackConfig{FailureThreshold: 1, Cooldown: time.Hour})
	s := fs.PrimaryOnly()
	allow := allowMethods["fixed window"]

	if _, err := allow(s, ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset(ctx, "k"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res, err := allow(s, ctx, 2); err != nil || !res.Allowed {
		t.Fatalf("after Reset: allowed=%v err=%v", res.Allowed, err)
	}

	primary.down = true
	for _, want := range []error{errDown, ErrCircuitOpen} { // never reports a reset that didn't happen
		if err := s.Reset(ctx, "k"); !errors.Is(err, want) {
			t.Errorf("Reset while down: err = %v, want %v", err, want)
		}
	}
	if secondary.calls != 0 {
		t.Errorf("secondary got %d calls, want 0", secondary.calls)
	}
}

func TestPrimaryOnly_CloseLeavesFallbackStoreOpen(t *testing.T) {
	closeErr := errors.New("closed")
	fs := mustFallback(t, FallbackConfig{
		Primary:   &probeStore{Store: NewMemory(), closeErr: closeErr},
		Secondary: NewMemory(),
	})
	if err := fs.PrimaryOnly().Close(); err != nil {
		t.Errorf("PrimaryOnly().Close() = %v, want nil: it must not close the primary", err)
	}
	if err := fs.Close(); !errors.Is(err, closeErr) {
		t.Errorf("Close() = %v, want %v", err, closeErr)
	}
}

func TestPrimaryOnly_ForwardsRequests(t *testing.T) {
	ctx := context.Background()
	tb := TokenBucketRequest{Key: "k", Rate: 5, Capacity: 20, Cost: 3, TTL: time.Hour}
	win := WindowRequest{Key: "k", Limit: 20, Window: time.Minute, Cost: 3, TTL: time.Hour}
	for method, allow := range map[string]func(Store) (EvalResult, error){
		"tb":  func(s Store) (EvalResult, error) { return s.AllowTokenBucket(ctx, tb) },
		"fw":  func(s Store) (EvalResult, error) { return s.AllowFixedWindow(ctx, win) },
		"swc": func(s Store) (EvalResult, error) { return s.AllowSlidingWindowCounter(ctx, win) },
		"swl": func(s Store) (EvalResult, error) { return s.AllowSlidingWindowLog(ctx, win) },
	} {
		primary := &methodStore{}
		fs := mustFallback(t, FallbackConfig{Primary: primary, Secondary: &methodStore{}, FallbackScaleFactor: 0.5})
		if res, err := allow(fs.PrimaryOnly()); err != nil || !res.Allowed {
			t.Errorf("%s: res=%+v err=%v, want allowed", method, res, err)
		}
		if primary.method != method {
			t.Errorf("%s was sent to %q", method, primary.method)
		}
		// The scale factor is for the secondary only.
		if (method == "tb" && primary.tb != tb) || (method != "tb" && primary.win != win) {
			t.Errorf("%s: primary got %+v %+v", method, primary.tb, primary.win)
		}
	}
}
