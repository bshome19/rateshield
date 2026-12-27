package store_test

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

// partlyDown fails one call in three, like a Redis Cluster with one of three nodes down.
type partlyDown struct {
	*store.Memory
	calls int
}

func (s *partlyDown) AllowFixedWindow(ctx context.Context, r store.WindowRequest) (store.EvalResult, error) {
	s.calls++
	if s.calls%3 == 0 {
		return store.EvalResult{}, errors.New("i/o timeout")
	}
	return s.Memory.AllowFixedWindow(ctx, r)
}

func TestFallback_FailureRateOpensTheCircuitInAPartialOutage(t *testing.T) {
	const requests = 300
	for _, tt := range []struct {
		rate      float64
		want      store.CircuitState
		wantCalls int
	}{
		{0, store.CircuitClosed, requests}, // every request still waits for the primary
		{0.3, store.CircuitOpen, 21},
	} {
		primary := &partlyDown{Memory: store.NewMemory()}
		fs, err := store.NewFallback(store.FallbackConfig{Primary: primary, FailureRate: tt.rate, Cooldown: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		for range requests {
			res, err := fs.AllowFixedWindow(t.Context(), store.WindowRequest{Key: "k", Limit: requests, Window: 24 * time.Hour, Cost: 1})
			if err != nil || !res.Allowed {
				t.Fatalf("rate %v: allowed=%v err=%v", tt.rate, res.Allowed, err)
			}
		}
		if got := fs.BreakerState(); got != tt.want || primary.calls != tt.wantCalls {
			t.Errorf("rate %v: state %v after %d primary calls, want %v after %d", tt.rate, got, primary.calls, tt.want, tt.wantCalls)
		}
		_ = fs.Close()
	}
}

func TestNewFallback_RejectsUnusableFailureRate(t *testing.T) {
	primary := store.NewMemory()
	defer func() { _ = primary.Close() }()
	for _, rate := range []float64{-0.1, 1.1, 30, math.NaN(), math.Inf(1)} {
		if _, err := store.NewFallback(store.FallbackConfig{Primary: primary, FailureRate: rate}); err == nil {
			t.Errorf("FailureRate %v was accepted", rate)
		}
	}
}
