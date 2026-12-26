package rateshield

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/bshome19/rateshield/store"
)

func TestResult_Allowed(t *testing.T) {
	now := time.Now()
	result := &Result{
		Allowed:    true,
		Limit:      100,
		Remaining:  95,
		ResetAt:    now.Add(time.Minute),
		RetryAfter: 0,
	}

	if !result.Allowed {
		t.Error("Expected Allowed to be true")
	}

	if result.Limit != 100 {
		t.Errorf("Expected Limit 100, got %d", result.Limit)
	}

	if result.Remaining != 95 {
		t.Errorf("Expected Remaining 95, got %d", result.Remaining)
	}

	if result.ResetAt.IsZero() {
		t.Error("Expected ResetAt to be set")
	}

	if result.RetryAfter != 0 {
		t.Errorf("Expected RetryAfter 0, got %v", result.RetryAfter)
	}
}

func TestResult_Denied(t *testing.T) {
	now := time.Now()
	result := &Result{
		Allowed:    false,
		Limit:      100,
		Remaining:  0,
		ResetAt:    now.Add(time.Minute),
		RetryAfter: 30 * time.Second,
	}

	if result.Allowed {
		t.Error("Expected Allowed to be false")
	}

	if result.Remaining != 0 {
		t.Errorf("Expected Remaining 0, got %d", result.Remaining)
	}

	if result.RetryAfter != 30*time.Second {
		t.Errorf("Expected RetryAfter 30s, got %v", result.RetryAfter)
	}
}

func TestResult_ZeroValues(t *testing.T) {
	result := &Result{}

	if result.Allowed {
		t.Error("Zero value Allowed should be false")
	}

	if result.Limit != 0 {
		t.Errorf("Zero value Limit should be 0, got %d", result.Limit)
	}

	if result.Remaining != 0 {
		t.Errorf("Zero value Remaining should be 0, got %d", result.Remaining)
	}

	if !result.ResetAt.IsZero() {
		t.Error("Zero value ResetAt should be zero time")
	}

	if result.RetryAfter != 0 {
		t.Errorf("Zero value RetryAfter should be 0, got %v", result.RetryAfter)
	}
}

// mockLimiter is a mock implementation of the Limiter interface for testing
type mockLimiter struct {
	allowResult *Result
	allowErr    error
	resetErr    error
	allowCalls  int
	resetCalls  int
	lastKey     string
	lastN       int64
}

func newMockLimiter(result *Result, err error) *mockLimiter {
	return &mockLimiter{
		allowResult: result,
		allowErr:    err,
	}
}

func (m *mockLimiter) Allow(ctx context.Context, key string) (*Result, error) {
	m.allowCalls++
	m.lastKey = key
	m.lastN = 1
	return m.allowResult, m.allowErr
}

func (m *mockLimiter) AllowN(ctx context.Context, key string, n int64) (*Result, error) {
	m.allowCalls++
	m.lastKey = key
	m.lastN = n
	return m.allowResult, m.allowErr
}

func (m *mockLimiter) Reset(ctx context.Context, key string) error {
	m.resetCalls++
	m.lastKey = key
	return m.resetErr
}

func (m *mockLimiter) Close() error {
	return nil
}

func TestLimiterInterface(t *testing.T) {
	// Verify mockLimiter implements Limiter interface
	var _ Limiter = (*mockLimiter)(nil)
}

func TestMockLimiter_Allow(t *testing.T) {
	expectedResult := &Result{
		Allowed:   true,
		Limit:     100,
		Remaining: 99,
	}

	mock := newMockLimiter(expectedResult, nil)
	ctx := context.Background()

	result, err := mock.Allow(ctx, "test-key")

	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if result != expectedResult {
		t.Error("Result does not match expected")
	}

	if mock.allowCalls != 1 {
		t.Errorf("Expected 1 Allow call, got %d", mock.allowCalls)
	}

	if mock.lastKey != "test-key" {
		t.Errorf("Expected key 'test-key', got '%s'", mock.lastKey)
	}

	if mock.lastN != 1 {
		t.Errorf("Expected n=1, got %d", mock.lastN)
	}
}

func TestMockLimiter_AllowError(t *testing.T) {
	expectedErr := errors.New("storage error")
	mock := newMockLimiter(nil, expectedErr)
	ctx := context.Background()

	result, err := mock.Allow(ctx, "test-key")

	if !errors.Is(err, expectedErr) {
		t.Errorf("Expected error %v, got %v", expectedErr, err)
	}

	if result != nil {
		t.Error("Expected nil result on error")
	}
}

func TestMockLimiter_AllowN(t *testing.T) {
	expectedResult := &Result{
		Allowed:   true,
		Limit:     100,
		Remaining: 90,
	}

	mock := newMockLimiter(expectedResult, nil)
	ctx := context.Background()

	result, err := mock.AllowN(ctx, "test-key", 10)

	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if result != expectedResult {
		t.Error("Result does not match expected")
	}

	if mock.lastN != 10 {
		t.Errorf("Expected n=10, got %d", mock.lastN)
	}
}

func TestMockLimiter_Reset(t *testing.T) {
	mock := &mockLimiter{}
	ctx := context.Background()

	err := mock.Reset(ctx, "test-key")

	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}

	if mock.resetCalls != 1 {
		t.Errorf("Expected 1 Reset call, got %d", mock.resetCalls)
	}

	if mock.lastKey != "test-key" {
		t.Errorf("Expected key 'test-key', got '%s'", mock.lastKey)
	}
}

func TestMockLimiter_ResetError(t *testing.T) {
	expectedErr := errors.New("reset error")
	mock := &mockLimiter{resetErr: expectedErr}
	ctx := context.Background()

	err := mock.Reset(ctx, "test-key")

	if !errors.Is(err, expectedErr) {
		t.Errorf("Expected error %v, got %v", expectedErr, err)
	}
}

func TestLimiterInterface_Compatibility(t *testing.T) {
	// Test that we can use Limiter interface polymorphically
	limiter := Limiter(newMockLimiter(&Result{Allowed: true}, nil))
	ctx := context.Background()

	result, err := limiter.Allow(ctx, "key")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}
	if !result.Allowed {
		t.Error("Expected request to be allowed")
	}
}

func TestResult_ResetAtInFuture(t *testing.T) {
	now := time.Now()
	resetAt := now.Add(5 * time.Minute)

	result := &Result{
		Allowed: true,
		ResetAt: resetAt,
	}

	if result.ResetAt.Before(now) {
		t.Error("ResetAt should be in the future")
	}

	duration := result.ResetAt.Sub(now)
	if duration < 4*time.Minute || duration > 6*time.Minute {
		t.Errorf("ResetAt duration unexpected: %v", duration)
	}
}

func TestResult_RetryAfterDuration(t *testing.T) {
	tests := []struct {
		name       string
		retryAfter time.Duration
	}{
		{"zero", 0},
		{"one second", time.Second},
		{"30 seconds", 30 * time.Second},
		{"one minute", time.Minute},
		{"sub-second", 500 * time.Millisecond},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := &Result{
				Allowed:    false,
				RetryAfter: tt.retryAfter,
			}

			if result.RetryAfter != tt.retryAfter {
				t.Errorf("Expected RetryAfter %v, got %v", tt.retryAfter, result.RetryAfter)
			}
		})
	}
}

// Test errors
func TestErrors(t *testing.T) {
	if ErrRateLimitExceeded == nil {
		t.Error("ErrRateLimitExceeded should not be nil")
	}
	if ErrRateLimitExceeded.Error() == "" {
		t.Error("ErrRateLimitExceeded should have a message")
	}

	if ErrInvalidKey == nil {
		t.Error("ErrInvalidKey should not be nil")
	}
	if ErrInvalidKey.Error() == "" {
		t.Error("ErrInvalidKey should have a message")
	}

	if ErrStoreUnavailable == nil {
		t.Error("ErrStoreUnavailable should not be nil")
	}
	if ErrStoreUnavailable.Error() == "" {
		t.Error("ErrStoreUnavailable should have a message")
	}

	if ErrInvalidConfig == nil {
		t.Error("ErrInvalidConfig should not be nil")
	}
	if ErrInvalidConfig.Error() == "" {
		t.Error("ErrInvalidConfig should have a message")
	}
}

func TestErrors_Unique(t *testing.T) {
	// Ensure all errors are unique
	errs := []error{
		ErrRateLimitExceeded,
		ErrInvalidKey,
		ErrStoreUnavailable,
		ErrInvalidConfig,
	}

	for i := 0; i < len(errs); i++ {
		for j := i + 1; j < len(errs); j++ {
			if errors.Is(errs[i], errs[j]) {
				t.Errorf("Errors at index %d and %d should be different", i, j)
			}
			if errs[i].Error() == errs[j].Error() {
				t.Errorf("Error messages at index %d and %d should be different", i, j)
			}
		}
	}
}

func TestErrors_Is(t *testing.T) {
	// Test that errors can be compared with errors.Is
	if !errors.Is(ErrRateLimitExceeded, ErrRateLimitExceeded) {
		t.Error("ErrRateLimitExceeded should match itself")
	}

	if errors.Is(ErrRateLimitExceeded, ErrInvalidKey) {
		t.Error("ErrRateLimitExceeded should not match ErrInvalidKey")
	}
	if ErrInvalidCost == nil || errors.Is(ErrInvalidCost, ErrInvalidKey) {
		t.Error("ErrInvalidCost should be defined and distinct")
	}
}

func TestLimiters_RejectInvalidCostAndNegativeTTL(t *testing.T) {
	ctx := t.Context()

	limiters := make([]Limiter, 0, 4)
	tb, err := New(WithAlgorithm(TokenBucketAlgorithm), WithRate(10), WithCapacity(10))
	if err != nil {
		t.Fatalf("New TokenBucket: %v", err)
	}
	limiters = append(limiters, tb)

	fw, err := New(WithAlgorithm(FixedWindowAlgorithm), WithLimit(10), WithWindow(time.Minute))
	if err != nil {
		t.Fatalf("New FixedWindow: %v", err)
	}
	limiters = append(limiters, fw)

	swc, err := New(WithAlgorithm(SlidingWindowCounterAlgorithm), WithLimit(10), WithWindow(time.Minute))
	if err != nil {
		t.Fatalf("New SlidingWindowCounter: %v", err)
	}
	limiters = append(limiters, swc)

	swl, err := New(WithAlgorithm(SlidingWindowAlgorithm), WithLimit(10), WithWindow(time.Minute))
	if err != nil {
		t.Fatalf("New SlidingWindow: %v", err)
	}
	limiters = append(limiters, swl)

	for i, lim := range limiters {
		defer func(l Limiter) { _ = l.Close() }(lim)
		for _, badN := range []int64{0, -1, -50} {
			if _, err := lim.AllowN(ctx, "k1", badN); !errors.Is(err, ErrInvalidCost) {
				t.Errorf("limiter %d AllowN(%d) err = %v, want ErrInvalidCost", i, badN, err)
			}
		}
	}

	if _, err := New(WithAlgorithm(TokenBucketAlgorithm), WithRate(1), WithCapacity(1), WithTTL(-time.Second)); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("expected ErrInvalidConfig for negative TTL, got %v", err)
	}
}

func TestLimiters_HooksAndPolicyResolver(t *testing.T) {
	ctx := t.Context()

	var allows, denies, hookErrs int
	hooks := HookFuncs{
		OnAllowFunc: func(key string, res Result) { allows++ },
		OnDenyFunc:  func(key string, res Result) { denies++ },
		OnErrorFunc: func(key string, err error) { hookErrs++ },
	}

	resolver := func(key string) (Policy, bool) {
		if key == "pro:tenant" {
			return Policy{Limit: 3, Window: time.Minute}, true
		}
		if key == "bad:tenant" {
			return Policy{Limit: -1, Window: time.Minute}, true
		}
		return Policy{}, false
	}

	fw, err := New(
		WithAlgorithm(FixedWindowAlgorithm),
		WithLimit(1),
		WithWindow(time.Minute),
		WithHooks(hooks),
		WithPolicyResolver(resolver),
	)
	if err != nil {
		t.Fatalf("New FixedWindow: %v", err)
	}
	defer func() { _ = fw.Close() }()

	// Free tier uses default limit=1
	res, err := fw.Allow(ctx, "free:tenant")
	if err != nil || !res.Allowed || res.Limit != 1 {
		t.Fatalf("free tier first req: res=%+v err=%v", res, err)
	}
	res, err = fw.Allow(ctx, "free:tenant")
	if err != nil || res.Allowed {
		t.Fatalf("free tier second req should deny: res=%+v err=%v", res, err)
	}

	// Pro tier gets dynamic limit=3
	for i := 0; i < 3; i++ {
		res, err = fw.Allow(ctx, "pro:tenant")
		if err != nil || !res.Allowed || res.Limit != 3 {
			t.Fatalf("pro tier req %d: res=%+v err=%v", i+1, res, err)
		}
	}
	res, err = fw.Allow(ctx, "pro:tenant")
	if err != nil || res.Allowed {
		t.Fatalf("pro tier 4th req should deny: res=%+v err=%v", res, err)
	}

	// Invalid dynamic policy falls back to the default limit=1 and is reported
	if res, err := fw.Allow(ctx, "bad:tenant"); err != nil || !res.Allowed || res.Limit != 1 {
		t.Fatalf("bad policy: res=%+v err=%v, want the default limit", res, err)
	}

	if allows != 5 || denies != 2 || hookErrs != 1 {
		t.Fatalf("unexpected hook counts: allows=%d denies=%d errs=%d", allows, denies, hookErrs)
	}

	// TokenBucket dynamic policy
	tb, err := New(
		WithAlgorithm(TokenBucketAlgorithm),
		WithRate(1),
		WithCapacity(1),
		WithPolicyResolver(func(key string) (Policy, bool) {
			if key == "burst" {
				return Policy{Rate: 10, Capacity: 5}, true
			}
			return Policy{}, false
		}),
	)
	if err != nil {
		t.Fatalf("New TokenBucket: %v", err)
	}
	defer func() { _ = tb.Close() }()

	tbRes, err := tb.Allow(ctx, "burst")
	if err != nil || !tbRes.Allowed || tbRes.Limit != 5 {
		t.Fatalf("unexpected TB dynamic policy result: res=%+v err=%v", tbRes, err)
	}
}

type failingPrimaryStore struct {
	err error
}

func (f *failingPrimaryStore) Reset(ctx context.Context, key string) error { return f.err }
func (f *failingPrimaryStore) AllowTokenBucket(ctx context.Context, key string, rate float64, capacity int64, n int64, ttl time.Duration) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}
func (f *failingPrimaryStore) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}
func (f *failingPrimaryStore) AllowSlidingWindowCounter(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}
func (f *failingPrimaryStore) AllowSlidingWindowLog(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (store.EvalResult, error) {
	return store.EvalResult{}, f.err
}
func (f *failingPrimaryStore) Close() error { return nil }

func TestLimiters_PropagateScaledFallbackLimit(t *testing.T) {
	ctx := t.Context()
	secondary := store.NewMemory()
	defer func() { _ = secondary.Close() }()

	fb, err := store.NewFallback(store.FallbackConfig{
		Primary:             &failingPrimaryStore{err: errors.New("primary down")},
		Secondary:           secondary,
		FallbackScaleFactor: 0.25, // 20 * 0.25 = 5
	})
	if err != nil {
		t.Fatalf("NewFallback: %v", err)
	}
	defer func() { _ = fb.Close() }()

	fw, err := New(
		WithAlgorithm(FixedWindowAlgorithm),
		WithLimit(20),
		WithWindow(time.Minute),
		WithStore(fb),
	)
	if err != nil {
		t.Fatalf("New FixedWindow: %v", err)
	}
	res, err := fw.Allow(ctx, "tenant")
	if err != nil {
		t.Fatalf("Allow failed: %v", err)
	}
	if res.Limit != 5 {
		t.Fatalf("expected Result.Limit to match scaled fallback limit 5, got %d", res.Limit)
	}
}

func TestLimiters_RejectNaNInfRateAndWindowOverflow(t *testing.T) {
	ctx := t.Context()
	mem := store.NewMemory()
	defer func() { _ = mem.Close() }()

	// Reject NaN / +Inf / -Inf rates in constructors.
	for _, badRate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, -1} {
		if _, err := NewTokenBucket(TokenBucketConfig{
			Rate:     badRate,
			Capacity: 5,
			Store:    mem,
		}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("NewTokenBucket(rate=%v) err=%v, want ErrInvalidConfig", badRate, err)
		}
	}

	// NaN / Inf rates returned by PolicyResolver must not lift the configured limit.
	tb, err := NewTokenBucket(TokenBucketConfig{
		Rate:     10,
		Capacity: 5,
		Store:    mem,
		PolicyResolver: func(key string) (Policy, bool) {
			if key == "nan" {
				return Policy{Rate: math.NaN(), Capacity: 5}, true
			}
			if key == "inf" {
				return Policy{Rate: math.Inf(1), Capacity: 5}, true
			}
			return Policy{}, false
		},
	})
	if err != nil {
		t.Fatalf("NewTokenBucket: %v", err)
	}
	for _, key := range []string{"nan", "inf"} {
		if res, err := tb.AllowN(ctx, key, 6); err != nil || res.Allowed || res.Limit != 5 {
			t.Errorf("%s policy rate: res=%+v err=%v, want cost 6 denied by capacity 5", key, res, err)
		}
	}

	// Window * 2 overflow guard across all window limiters.
	hugeWindow := time.Duration(math.MaxInt64/2 + 1)
	fw, err := NewFixedWindow(FixedWindowConfig{Limit: 5, Window: hugeWindow, Store: mem})
	if err != nil || fw.ttl != math.MaxInt64 {
		t.Fatalf("FixedWindow huge window: ttl=%v err=%v", fw.ttl, err)
	}
	swc, err := NewSlidingWindowCounter(SlidingWindowCounterConfig{Limit: 5, Window: hugeWindow, Store: mem})
	if err != nil || swc.ttl != math.MaxInt64 {
		t.Fatalf("SlidingWindowCounter huge window: ttl=%v err=%v", swc.ttl, err)
	}
	sw, err := NewSlidingWindow(SlidingWindowConfig{Limit: 5, Window: hugeWindow, Store: mem})
	if err != nil || sw.ttl != math.MaxInt64 {
		t.Fatalf("SlidingWindow huge window: ttl=%v err=%v", sw.ttl, err)
	}

	// Dynamic PolicyResolver expanding Window with p.TTL == 0 must raise ttl >= resolved window.
	dynSW, err := NewSlidingWindow(SlidingWindowConfig{
		Limit:  2,
		Window: 10 * time.Millisecond,
		TTL:    20 * time.Millisecond,
		Store:  mem,
		PolicyResolver: func(key string) (Policy, bool) {
			if key == "long" {
				return Policy{Limit: 1, Window: 200 * time.Millisecond}, true
			}
			return Policy{}, false
		},
	})
	if err != nil {
		t.Fatalf("NewSlidingWindow dynamic: %v", err)
	}
	if res, err := dynSW.Allow(ctx, "long"); err != nil || !res.Allowed {
		t.Fatalf("first long window req: res=%+v err=%v", res, err)
	}
	time.Sleep(40 * time.Millisecond) // > default 20ms TTL, < dynamic 200ms window
	if res, err := dynSW.Allow(ctx, "long"); err != nil || res.Allowed {
		t.Fatalf("expected dynamic long-window entry to survive past default TTL, got res=%+v err=%v", res, err)
	}
}
