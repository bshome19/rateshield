package rateshield

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

// fakeLimiter returns a fixed outcome and records how it is used.
type fakeLimiter struct {
	res      Result
	err      error // returned by every method
	allowed  int
	resets   int
	closes   int
	lastCost int64
}

func (f *fakeLimiter) Allow(ctx context.Context, key string) (Result, error) {
	return f.AllowN(ctx, key, 1)
}

func (f *fakeLimiter) AllowN(_ context.Context, _ string, n int64) (Result, error) {
	f.allowed++
	f.lastCost = n
	return f.res, f.err
}

func (f *fakeLimiter) Reset(context.Context, string) error { f.resets++; return f.err }
func (f *fakeLimiter) Close() error                        { f.closes++; return f.err }

func mustNew(t *testing.T, opts ...Option) Limiter {
	t.Helper()
	lim, err := New(opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = lim.Close() })
	return lim
}

func mustMulti(t *testing.T, limiters ...Limiter) *Multi {
	t.Helper()
	m, err := NewMulti(limiters...)
	if err != nil {
		t.Fatalf("NewMulti: %v", err)
	}
	return m
}

// A request passes only if every limit allows it, whichever limit runs out first.
func TestMulti_EnforcesEveryLimit(t *testing.T) {
	for _, alg := range allAlgorithms {
		for _, limits := range [][2]int64{{2, 5}, {5, 2}} {
			t.Run(fmt.Sprintf("algorithm %d limits %v", alg, limits), func(t *testing.T) {
				s := store.NewMemory()
				defer func() { _ = s.Close() }()
				m := mustMulti(t,
					mustNew(t, append(quota(alg, limits[0]), WithName("a"), WithStore(s))...),
					mustNew(t, append(quota(alg, limits[1]), WithName("b"), WithStore(s))...),
				)
				for i, want := range []bool{true, true, false} {
					res, err := m.Allow(t.Context(), "user")
					if err != nil || res.Allowed != want || res.Limit != 2 {
						t.Fatalf("request %d: res=%+v err=%v, want allowed=%v with limit 2", i+1, res, err, want)
					}
				}
				if res, err := m.Allow(t.Context(), "other"); err != nil || !res.Allowed {
					t.Fatalf("another key: res=%+v err=%v, want allowed", res, err)
				}
			})
		}
	}
}

// Requests denied by the first limit must not use up the later ones.
func TestMulti_StopsAtFirstDenial(t *testing.T) {
	short := mustNew(t, quota(FixedWindowAlgorithm, 2)...)
	long := mustNew(t, quota(FixedWindowAlgorithm, 100)...)
	m := mustMulti(t, short, long)
	for range 50 {
		if _, err := m.Allow(t.Context(), "user"); err != nil {
			t.Fatal(err)
		}
	}
	res, err := long.Allow(t.Context(), "user")
	if err != nil || res.Remaining != 97 { // 2 allowed requests and this one
		t.Fatalf("long limit after 48 denials: res=%+v err=%v, want 97 remaining", res, err)
	}
}

func TestMulti_ReportsTheLimitThatMatters(t *testing.T) {
	now := time.Now()
	roomy := Result{Allowed: true, Limit: 100, Remaining: 50, ResetAt: now.Add(time.Hour)}
	tight := Result{Allowed: true, Limit: 10, Remaining: 3, ResetAt: now.Add(time.Second)}
	tightLater := Result{Allowed: true, Limit: 1000, Remaining: 3, ResetAt: now.Add(time.Minute)}
	denied := Result{Limit: 20, ResetAt: now.Add(time.Minute), RetryAfter: 7 * time.Second}

	tests := []struct {
		name    string
		results []Result
		want    Result
	}{
		{"single", []Result{roomy}, roomy},
		{"tightest last", []Result{roomy, tight}, tight},
		{"tightest first", []Result{tight, roomy}, tight},
		{"equal, later reset last", []Result{tight, tightLater}, tightLater},
		{"equal, later reset first", []Result{tightLater, tight}, tightLater},
		{"denied last", []Result{tight, denied}, denied},
		{"denied first", []Result{denied, tight}, denied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lims []Limiter
			for _, r := range tt.results {
				lims = append(lims, &fakeLimiter{res: r})
			}
			got, err := mustMulti(t, lims...).AllowN(t.Context(), "user", 4)
			if err != nil || got != tt.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tt.want)
			}
			if cost := lims[0].(*fakeLimiter).lastCost; cost != 4 {
				t.Errorf("cost passed on = %d, want 4", cost)
			}
		})
	}
}

func TestMulti_StoreErrorStopsAndIsReturned(t *testing.T) {
	errStore := errors.New("store down")
	failing := &fakeLimiter{err: errStore}
	after := &fakeLimiter{res: Result{Allowed: true}}
	m := mustMulti(t, &fakeLimiter{res: Result{Allowed: true, Remaining: 1}}, failing, after)

	res, err := m.Allow(t.Context(), "user")
	if !errors.Is(err, errStore) || res != (Result{}) {
		t.Fatalf("got %+v, %v; want a zero Result and the store error", res, err)
	}
	if after.allowed != 0 {
		t.Error("a limiter after the failing one was still checked")
	}
}

func TestMulti_InvalidArgsReachNoLimiter(t *testing.T) {
	f := &fakeLimiter{res: Result{Allowed: true}}
	m := mustMulti(t, f)
	if _, err := m.Allow(t.Context(), ""); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("empty key: err = %v, want ErrInvalidKey", err)
	}
	if _, err := m.AllowN(t.Context(), "user", 0); !errors.Is(err, ErrInvalidCost) {
		t.Errorf("zero cost: err = %v, want ErrInvalidCost", err)
	}
	if err := m.Reset(t.Context(), ""); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Reset with an empty key: err = %v, want ErrInvalidKey", err)
	}
	if f.allowed+f.resets != 0 {
		t.Error("an invalid call reached the limiter")
	}
}

// One failure must not keep the others from being reset or closed.
func TestMulti_ResetAndCloseReachEveryLimiter(t *testing.T) {
	err1, err2 := errors.New("first"), errors.New("second")
	fakes := []*fakeLimiter{{err: err1}, {}, {err: err2}}
	m := mustMulti(t, fakes[0], fakes[1], fakes[2])

	for name, err := range map[string]error{"Reset": m.Reset(t.Context(), "user"), "Close": m.Close()} {
		if !errors.Is(err, err1) || !errors.Is(err, err2) {
			t.Errorf("%s: err = %v, want both errors", name, err)
		}
	}
	for i, f := range fakes {
		if f.resets != 1 || f.closes != 1 {
			t.Errorf("limiter %d: %d resets and %d closes, want 1 of each", i, f.resets, f.closes)
		}
	}
}

func TestMulti_ResetRestoresQuota(t *testing.T) {
	m := mustMulti(t, mustNew(t, quota(TokenBucketAlgorithm, 1)...), mustNew(t, quota(FixedWindowAlgorithm, 1)...))
	for _, want := range []bool{true, false} {
		if res, err := m.Allow(t.Context(), "user"); err != nil || res.Allowed != want {
			t.Fatalf("res=%+v err=%v, want allowed=%v", res, err, want)
		}
	}
	if err := m.Reset(t.Context(), "user"); err != nil {
		t.Fatal(err)
	}
	if res, err := m.Allow(t.Context(), "user"); err != nil || !res.Allowed {
		t.Fatalf("after Reset: res=%+v err=%v, want allowed", res, err)
	}
}

// uncomparableStore panics if compared with ==.
type uncomparableStore struct {
	store.Store
	_ []int
}

func TestNewMulti_RejectsMistakes(t *testing.T) {
	s1, s2 := store.NewMemory(), store.NewMemory()
	t.Cleanup(func() { _, _ = s1.Close(), s2.Close() })
	lim := func(alg Algorithm, name string, s store.Store) Limiter {
		return mustNew(t, append(quota(alg, 5), WithName(name), WithStore(s))...)
	}
	var nilBucket *TokenBucket
	nested := mustMulti(t, lim(FixedWindowAlgorithm, "a", s1))
	odd := uncomparableStore{Store: s1}

	tests := []struct {
		name     string
		limiters []Limiter
		ok       bool
	}{
		{"none", nil, false},
		{"nil", []Limiter{lim(FixedWindowAlgorithm, "", s1), nil}, false},
		{"typed nil", []Limiter{nilBucket}, false},
		{"same name inside a nested Multi", []Limiter{nested, lim(FixedWindowAlgorithm, "a", s1)}, false},
		{"different names", []Limiter{lim(FixedWindowAlgorithm, "a", s1), lim(FixedWindowAlgorithm, "b", s1)}, true},
		{"different stores", []Limiter{lim(FixedWindowAlgorithm, "a", s1), lim(FixedWindowAlgorithm, "a", s2)}, true},
		{"different algorithms", []Limiter{lim(FixedWindowAlgorithm, "a", s1), lim(TokenBucketAlgorithm, "a", s1)}, true},
		{"own stores", []Limiter{mustNew(t), mustNew(t)}, true},
		{"uncomparable stores", []Limiter{lim(FixedWindowAlgorithm, "a", odd), lim(FixedWindowAlgorithm, "a", odd)}, true},
		{"custom limiters", []Limiter{&fakeLimiter{}, &fakeLimiter{}}, true},
	}
	for _, alg := range allAlgorithms {
		if m, err := NewMulti(lim(alg, "a", s1), lim(alg, "a", s1)); !errors.Is(err, ErrInvalidConfig) || m != nil {
			t.Errorf("same store, algorithm %d and name: NewMulti = %v, %v; want nil and ErrInvalidConfig", alg, m, err)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := NewMulti(tt.limiters...)
			if tt.ok && (err != nil || m == nil) {
				t.Fatalf("NewMulti: %v, want success", err)
			}
			if !tt.ok && (!errors.Is(err, ErrInvalidConfig) || m != nil) {
				t.Fatalf("NewMulti = %v, %v; want nil and ErrInvalidConfig", m, err)
			}
		})
	}
}

// The caller may reuse the slice it passed with "...".
func TestNewMulti_CopiesItsArguments(t *testing.T) {
	lims := []Limiter{&fakeLimiter{res: Result{Allowed: true}}}
	m := mustMulti(t, lims...)
	lims[0] = nil
	if res, err := m.Allow(t.Context(), "user"); err != nil || !res.Allowed {
		t.Fatalf("res=%+v err=%v, want allowed", res, err)
	}
}

func TestMulti_ConcurrentRequestsNeverExceedAnyLimit(t *testing.T) {
	m := mustMulti(t, mustNew(t, quota(TokenBucketAlgorithm, 80)...), mustNew(t, quota(FixedWindowAlgorithm, 50)...))
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if res, err := m.Allow(t.Context(), "user"); err == nil && res.Allowed {
					allowed.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 50 {
		t.Fatalf("%d requests allowed, want 50", allowed.Load())
	}
}

func TestMulti_AllowDoesNotAllocate(t *testing.T) {
	m := mustMulti(t, mustNew(t, quota(TokenBucketAlgorithm, 1<<40)...), mustNew(t, quota(FixedWindowAlgorithm, 1<<40)...))
	ctx := t.Context()
	if allocs := testing.AllocsPerRun(200, func() { _, _ = m.Allow(ctx, "user") }); allocs != 0 {
		t.Errorf("Allow allocates %v times, want 0", allocs)
	}
}

// A FallbackStore and its PrimaryOnly store count in the same primary, so they share quotas too.
func TestNewMulti_RejectsAFallbackStoreAndItsPrimaryOnly(t *testing.T) {
	fallback := func() *store.FallbackStore {
		fs, err := store.NewFallback(store.FallbackConfig{Primary: store.NewMemory()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Close() })
		return fs
	}
	limiter := func(s store.Store, name string) Limiter {
		lim, err := New(WithStore(s), WithName(name), WithAlgorithm(FixedWindowAlgorithm), WithLimit(5), WithWindow(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return lim
	}
	fs, other := fallback(), fallback()
	tests := []struct {
		name string
		a, b Limiter
		ok   bool
	}{
		{"same name", limiter(fs, "a"), limiter(fs.PrimaryOnly(), "a"), false},
		{"both PrimaryOnly", limiter(fs.PrimaryOnly(), ""), limiter(fs.PrimaryOnly(), ""), false},
		{"different names", limiter(fs, "a"), limiter(fs.PrimaryOnly(), "b"), true},
		{"different fallback stores", limiter(fs, "a"), limiter(other.PrimaryOnly(), "a"), true},
	}
	for _, tt := range tests {
		if _, err := NewMulti(tt.a, tt.b); (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrInvalidConfig)) {
			t.Errorf("%s: err=%v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}
