package rateshield

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/bshome19/rateshield/store"
)

// Multi enforces several limits on the same key, such as 10 requests per second and 1,000 per day.
// Create one with NewMulti.
type Multi struct {
	limiters []Limiter
}

var _ Limiter = (*Multi)(nil)

// NewMulti returns a Limiter that allows a request only if every one of limiters allows it.
//
// Limiters are checked in the order given, and checking stops at the first one that denies the request
// or fails. Limiters checked before it have already counted the request, so put the shortest window
// first: otherwise requests denied by a per-second limit still use up the daily quota. The checks are
// separate store calls, so with Redis each limiter adds a round trip.
//
// A denied request returns the Result of the limiter that denied it. An allowed one returns the Result
// with the fewest requests remaining, or the latest ResetAt if several have equally few.
//
// Each limiter keeps its own Hooks, so OnAllow can run for a request that a later limiter denies.
//
// NewMulti returns ErrInvalidConfig if there are no limiters, if one is nil, or if two built-in
// limiters have the same store, algorithm and name, because they would use up each other's quota.
// A store.FallbackStore and the store from its PrimaryOnly method count as the same store.
// Use WithName to tell them apart.
func NewMulti(limiters ...Limiter) (*Multi, error) {
	if len(limiters) == 0 {
		return nil, fmt.Errorf("%w: NewMulti needs at least one limiter", ErrInvalidConfig)
	}
	m := &Multi{limiters: make([]Limiter, len(limiters))}
	copy(m.limiters, limiters)

	var seen []quotaID
	for i, lim := range m.limiters {
		if isNil(lim) {
			return nil, fmt.Errorf("%w: limiter %d passed to NewMulti is nil; check the error from creating it", ErrInvalidConfig, i+1)
		}
		q, ok := lim.(quotaOwner)
		if !ok {
			continue
		}
		for _, id := range q.quotaIDs() {
			for _, other := range seen {
				if id.equal(other) {
					return nil, fmt.Errorf("%w: limiter %d passed to NewMulti has the same store, algorithm and name as an earlier one, "+
						"so they would use up each other's quota; give them different names", ErrInvalidConfig, i+1)
				}
			}
			seen = append(seen, id)
		}
	}
	return m, nil
}

// Allow checks if a single request is allowed by every limiter.
func (m *Multi) Allow(ctx context.Context, key string) (Result, error) {
	return m.AllowN(ctx, key, 1)
}

// AllowN checks if n requests are allowed by every limiter. Each limiter allows or denies all n
// together, but limiters checked before a denial have already counted them.
func (m *Multi) AllowN(ctx context.Context, key string, n int64) (Result, error) {
	if err := validateAllowArgs(key, n); err != nil {
		return Result{}, err
	}
	var tightest Result
	for i, lim := range m.limiters {
		res, err := lim.AllowN(ctx, key, n)
		if err != nil {
			return Result{}, err
		}
		if !res.Allowed {
			return res, nil
		}
		if i == 0 || res.Remaining < tightest.Remaining ||
			(res.Remaining == tightest.Remaining && res.ResetAt.After(tightest.ResetAt)) {
			tightest = res
		}
	}
	return tightest, nil
}

// Reset resets every limiter for a key. It tries all of them and returns their errors joined.
func (m *Multi) Reset(ctx context.Context, key string) error {
	if key == "" {
		return ErrInvalidKey
	}
	errs := make([]error, 0, len(m.limiters))
	for _, lim := range m.limiters {
		errs = append(errs, lim.Reset(ctx, key))
	}
	return errors.Join(errs...)
}

// Close closes every limiter. As usual, that does not close stores supplied by the caller.
func (m *Multi) Close() error {
	errs := make([]error, 0, len(m.limiters))
	for _, lim := range m.limiters {
		errs = append(errs, lim.Close())
	}
	return errors.Join(errs...)
}

// quotaID identifies the state a built-in limiter uses. Stores keep each algorithm's state separately.
type quotaID struct {
	store     store.Store
	algorithm Algorithm
	keyPrefix string
}

func (q quotaID) equal(other quotaID) bool {
	return q.algorithm == other.algorithm && q.keyPrefix == other.keyPrefix &&
		reflect.ValueOf(q.store).Comparable() && // comparing other custom stores would panic
		q.store == other.store
}

// countingStore returns the store that holds the counts of s, which differs for FallbackStore.PrimaryOnly.
func countingStore(s store.Store) store.Store {
	if u, ok := s.(interface{ Unwrap() store.Store }); ok {
		return u.Unwrap()
	}
	return s
}

// quotaOwner is implemented by the built-in limiters.
type quotaOwner interface {
	quotaIDs() []quotaID
}

func (tb *TokenBucket) quotaIDs() []quotaID {
	return []quotaID{{countingStore(tb.store), TokenBucketAlgorithm, tb.keyPrefix}}
}

func (fw *FixedWindow) quotaIDs() []quotaID {
	return []quotaID{{countingStore(fw.store), FixedWindowAlgorithm, fw.keyPrefix}}
}

func (swc *SlidingWindowCounter) quotaIDs() []quotaID {
	return []quotaID{{countingStore(swc.store), SlidingWindowCounterAlgorithm, swc.keyPrefix}}
}

func (sw *SlidingWindowLog) quotaIDs() []quotaID {
	return []quotaID{{countingStore(sw.store), SlidingWindowLogAlgorithm, sw.keyPrefix}}
}

func (m *Multi) quotaIDs() []quotaID {
	var ids []quotaID
	for _, lim := range m.limiters {
		if q, ok := lim.(quotaOwner); ok {
			ids = append(ids, q.quotaIDs()...)
		}
	}
	return ids
}

// isNil also reports typed nil pointers, such as the *TokenBucket that NewTokenBucket returns with an error.
func isNil(lim Limiter) bool {
	if lim == nil {
		return true
	}
	v := reflect.ValueOf(lim)
	return v.Kind() == reflect.Pointer && v.IsNil()
}
