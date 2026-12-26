package rateshield

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/bshome19/rateshield/store"
)

type ctxKey struct{}

// Hooks and policy resolvers need the request's context for tracing and cancellation.
func TestCallbacks_ReceiveRequestContext(t *testing.T) {
	ctx := context.WithValue(t.Context(), ctxKey{}, "trace-1")
	for _, alg := range allAlgorithms {
		var calls []string
		note := func(ctx context.Context, what, key string) {
			calls = append(calls, fmt.Sprintf("%s %s %v", what, key, ctx.Value(ctxKey{})))
		}
		hooks := Hooks{
			OnAllow: func(ctx context.Context, key string, _ Result) { note(ctx, "allow", key) },
			OnDeny:  func(ctx context.Context, key string, _ Result) { note(ctx, "deny", key) },
			OnError: func(ctx context.Context, key string, _ error) { note(ctx, "error", key) },
		}
		resolver := func(ctx context.Context, key string) (Policy, bool) {
			note(ctx, "policy", key)
			return Policy{}, key == "bad"
		}
		lim, err := New(append(quota(alg, 1), WithHooks(hooks), WithPolicyResolver(resolver))...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		for _, key := range []string{"k", "k", "bad"} {
			if _, err := lim.Allow(ctx, key); err != nil {
				t.Fatalf("Allow: %v", err)
			}
		}
		_ = lim.Close()

		down, err := New(append(quota(alg, 1), WithHooks(hooks), WithStore(&failingPrimaryStore{err: errors.New("down")}))...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if res, err := down.Allow(ctx, "down"); err == nil || res != (Result{}) {
			t.Errorf("failing store: res=%+v err=%v, want an error and a zero Result", res, err)
		}

		want := []string{
			"policy k trace-1", "allow k trace-1",
			"policy k trace-1", "deny k trace-1",
			"policy bad trace-1", "error bad trace-1", "allow bad trace-1",
			"error down trace-1",
		}
		if !slices.Equal(calls, want) {
			t.Errorf("algorithm %d: calls = %q, want %q", alg, calls, want)
		}
	}
}

func TestErrInvalidCost_IsTheStoreError(t *testing.T) {
	if !errors.Is(ErrInvalidCost, store.ErrInvalidCost) {
		t.Error("store.ErrInvalidCost and ErrInvalidCost should be the same error")
	}
}

// Allow replaced AllowFast, so it must not allocate either, even through the interface.
func TestAllow_DoesNotAllocate(t *testing.T) {
	for _, alg := range []Algorithm{TokenBucketAlgorithm, FixedWindowAlgorithm, SlidingWindowCounterAlgorithm} {
		lim, err := New(quota(alg, 1000)...)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		ctx := t.Context()
		allocs := testing.AllocsPerRun(200, func() {
			if _, err := lim.Allow(ctx, "k"); err != nil {
				t.Fatal(err)
			}
		})
		_ = lim.Close()
		if allocs != 0 {
			t.Errorf("algorithm %d: Allow makes %v allocations, want 0", alg, allocs)
		}
	}
}
