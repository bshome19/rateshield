package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func TestNewMemory(t *testing.T) {
	m := NewMemory()
	if m == nil {
		t.Fatal("NewMemory returned nil")
	}
	defer func() { _ = m.Close() }()

	if m.shards[0] == nil {
		t.Error("shards not initialized")
	}
	if m.closeCh == nil {
		t.Error("closeCh not initialized")
	}
}

func TestMemory_GetNewKey(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	// Get non-existent key should return empty state
	state, err := m.Get(ctx, "non-existent")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if !state.LastUpdate.IsZero() {
		t.Error("Expected zero LastUpdate for new key")
	}
	if state.Tokens != 0 {
		t.Errorf("Expected 0 tokens, got %f", state.Tokens)
	}
	if state.Count != 0 {
		t.Errorf("Expected 0 count, got %d", state.Count)
	}
	if state.Requests == nil {
		t.Error("Requests should be initialized")
	}
}

func TestMemory_SetAndGet(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	now := time.Now()
	newState := &State{
		Tokens:      5.5,
		LastUpdate:  now,
		Count:       10,
		WindowStart: now.Add(-time.Minute),
		Requests:    []time.Time{now},
	}
	err := m.Set(ctx, key, newState, time.Hour)
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	// Get the value back
	state, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if state.Tokens != 5.5 {
		t.Errorf("Expected tokens 5.5, got %f", state.Tokens)
	}
	if state.Count != 10 {
		t.Errorf("Expected count 10, got %d", state.Count)
	}
	if len(state.Requests) != 1 {
		t.Errorf("Expected 1 request, got %d", len(state.Requests))
	}
}

func TestMemory_SetCopiesData(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	// Create state with requests
	now := time.Now()
	requests := []time.Time{now, now.Add(time.Second)}
	state := &State{
		Tokens:   5,
		Requests: requests,
	}

	err := m.Set(ctx, key, state, time.Hour)
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	// Modify original
	requests[0] = time.Time{}
	state.Tokens = 999

	// Get should return unmodified data
	retrieved, _ := m.Get(ctx, key)
	if retrieved.Requests[0].IsZero() {
		t.Error("Store should have copied the requests slice")
	}
	if retrieved.Tokens == 999 {
		t.Error("Store should have copied the tokens value")
	}
}

func TestMemory_GetCopiesData(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	now := time.Now()
	state := &State{
		Tokens:   5,
		Requests: []time.Time{now},
	}
	_ = m.Set(ctx, key, state, time.Hour)

	// Get and modify
	retrieved, _ := m.Get(ctx, key)
	retrieved.Tokens = 999
	if len(retrieved.Requests) > 0 {
		retrieved.Requests[0] = time.Time{}
	}

	// Get again - should be unchanged
	retrieved2, _ := m.Get(ctx, key)
	if retrieved2.Tokens == 999 {
		t.Error("Get should return a copy (tokens)")
	}
	if len(retrieved2.Requests) > 0 && retrieved2.Requests[0].IsZero() {
		t.Error("Get should return a copy (requests)")
	}
}

func TestMemory_Increment(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	// First increment
	count, err := m.Increment(ctx, key, time.Hour)
	if err != nil {
		t.Fatalf("Increment failed: %v", err)
	}
	if count != 1 {
		t.Errorf("Expected count 1, got %d", count)
	}

	// Second increment
	count, err = m.Increment(ctx, key, time.Hour)
	if err != nil {
		t.Fatalf("Increment failed: %v", err)
	}
	if count != 2 {
		t.Errorf("Expected count 2, got %d", count)
	}

	// Third increment
	count, err = m.Increment(ctx, key, time.Hour)
	if err != nil {
		t.Fatalf("Increment failed: %v", err)
	}
	if count != 3 {
		t.Errorf("Expected count 3, got %d", count)
	}
}

func TestMemory_IncrementMultipleKeys(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	// Increment different keys
	count1, _ := m.Increment(ctx, "key1", time.Hour)
	count2, _ := m.Increment(ctx, "key2", time.Hour)
	count1b, _ := m.Increment(ctx, "key1", time.Hour)

	if count1 != 1 {
		t.Errorf("Expected key1 count 1, got %d", count1)
	}
	if count2 != 1 {
		t.Errorf("Expected key2 count 1, got %d", count2)
	}
	if count1b != 2 {
		t.Errorf("Expected key1 second increment to be 2, got %d", count1b)
	}
}

func TestMemory_Reset(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	// Set a value
	state := &State{Tokens: 10, LastUpdate: time.Now()}
	_ = m.Set(ctx, key, state, time.Hour)

	// Verify it exists
	retrieved, _ := m.Get(ctx, key)
	if retrieved.LastUpdate.IsZero() {
		t.Error("State should exist before reset")
	}

	// Reset
	err := m.Reset(ctx, key)
	if err != nil {
		t.Fatalf("Reset failed: %v", err)
	}

	// Should be gone
	retrieved, _ = m.Get(ctx, key)
	if !retrieved.LastUpdate.IsZero() {
		t.Error("Expected zero state after reset")
	}
}

func TestMemory_ResetNonExistent(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	// Reset non-existent key should not error
	err := m.Reset(ctx, "non-existent")
	if err != nil {
		t.Errorf("Reset of non-existent key should not error: %v", err)
	}
}

func TestMemory_TTLExpiry(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	// Set with short TTL
	state := &State{Tokens: 10, LastUpdate: time.Now()}
	_ = m.Set(ctx, key, state, 50*time.Millisecond)

	// Should exist initially
	retrieved, _ := m.Get(ctx, key)
	if retrieved.LastUpdate.IsZero() {
		t.Error("Expected state to exist")
	}

	// Wait for expiry
	time.Sleep(100 * time.Millisecond)

	// Should be expired
	retrieved, _ = m.Get(ctx, key)
	if !retrieved.LastUpdate.IsZero() {
		t.Error("Expected state to be expired")
	}
}

func TestMemory_TTLRefresh(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	// Set with short TTL
	state := &State{Tokens: 10, LastUpdate: time.Now()}
	_ = m.Set(ctx, key, state, 100*time.Millisecond)

	// Wait a bit
	time.Sleep(50 * time.Millisecond)

	// Update with new TTL
	state.Tokens = 20
	_ = m.Set(ctx, key, state, 100*time.Millisecond)

	// Wait past original expiry
	time.Sleep(70 * time.Millisecond)

	// Should still exist (TTL was refreshed)
	retrieved, _ := m.Get(ctx, key)
	if retrieved.LastUpdate.IsZero() {
		t.Error("Expected state to exist (TTL was refreshed)")
	}
	if retrieved.Tokens != 20 {
		t.Errorf("Expected tokens 20, got %f", retrieved.Tokens)
	}
}

func TestMemory_ConcurrentIncrement(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "concurrent-key"

	var wg sync.WaitGroup

	// Concurrent increments
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = m.Increment(ctx, key, time.Hour)
		}()
	}

	wg.Wait()

	// Verify count
	state, _ := m.Get(ctx, key)
	if state.Count != 100 {
		t.Errorf("Expected count 100, got %d", state.Count)
	}
}

func TestMemory_ConcurrentReadWrite(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	var wg sync.WaitGroup

	// Writers
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := "key"
			state := &State{Tokens: float64(id), LastUpdate: time.Now()}
			_ = m.Set(ctx, key, state, time.Hour)
		}(i)
	}

	// Readers
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = m.Get(ctx, "key")
		}()
	}

	wg.Wait()
	// If we get here without a race condition, test passes
}

func TestMemory_ConcurrentDifferentKeys(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	var wg sync.WaitGroup

	// Concurrent operations on different keys
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := string(rune('a' + id%26))
			_, _ = m.Increment(ctx, key, time.Hour)
			_, _ = m.Get(ctx, key)
		}(i)
	}

	wg.Wait()
}

func TestMemory_Close(t *testing.T) {
	m := NewMemory()

	err := m.Close()
	if err != nil {
		t.Errorf("Close failed: %v", err)
	}

	// Idempotent close - calling again must not panic
	err = m.Close()
	if err != nil {
		t.Errorf("Repeated Close failed: %v", err)
	}
}

func TestMemory_StateFields(t *testing.T) {
	// Test State struct fields
	now := time.Now()
	state := &State{
		Tokens:      10.5,
		LastUpdate:  now,
		Count:       5,
		WindowStart: now.Add(-time.Minute),
		Requests:    []time.Time{now, now.Add(time.Second)},
	}

	if state.Tokens != 10.5 {
		t.Errorf("Expected Tokens 10.5, got %f", state.Tokens)
	}
	if !state.LastUpdate.Equal(now) {
		t.Error("LastUpdate mismatch")
	}
	if state.Count != 5 {
		t.Errorf("Expected Count 5, got %d", state.Count)
	}
	if len(state.Requests) != 2 {
		t.Errorf("Expected 2 requests, got %d", len(state.Requests))
	}
}

func TestMemory_EmptyRequests(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	key := "test-key"

	// Set state with nil requests
	state := &State{
		Tokens: 5,
	}
	err := m.Set(ctx, key, state, time.Hour)
	if err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	// Get should handle nil requests
	retrieved, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if retrieved.Tokens != 5 {
		t.Errorf("Expected tokens 5, got %f", retrieved.Tokens)
	}
}

func TestMemory_AtomicAlgorithms(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	now := time.Now()

	// Token Bucket
	tbRes, err := m.AllowTokenBucket(ctx, "tb_key", 10.0, 5, 1, time.Minute)
	if err != nil || !tbRes.Allowed {
		t.Errorf("Memory AllowTokenBucket failed: %v", err)
	}

	// Fixed Window
	fwRes, err := m.AllowFixedWindow(ctx, "fw_key", 5, time.Minute, 1, time.Minute)
	if err != nil || !fwRes.Allowed {
		t.Errorf("Memory AllowFixedWindow failed: %v", err)
	}

	// Sliding Window Counter
	swcRes, err := m.AllowSlidingWindowCounter(ctx, "swc_key", 5, time.Minute, 1, time.Minute)
	if err != nil || !swcRes.Allowed {
		t.Errorf("Memory AllowSlidingWindowCounter failed: %v", err)
	}

	// Sliding Window Log
	swlRes, err := m.AllowSlidingWindowLog(ctx, "swl_key", 5, time.Minute, 1, time.Minute)
	if err != nil || !swlRes.Allowed {
		t.Errorf("Memory AllowSlidingWindowLog failed: %v", err)
	}

	// Edge case: n > limit
	fwExceed, _ := m.AllowFixedWindow(ctx, "fw_exceed", 2, time.Minute, 5, time.Minute)
	if fwExceed.Allowed {
		t.Error("Expected fwExceed to be denied")
	}

	swcExceed, _ := m.AllowSlidingWindowCounter(ctx, "swc_exceed", 2, time.Minute, 5, time.Minute)
	if swcExceed.Allowed {
		t.Error("Expected swcExceed to be denied")
	}

	swlExceed, _ := m.AllowSlidingWindowLog(ctx, "swl_exceed", 2, time.Minute, 5, time.Minute)
	if swlExceed.Allowed {
		t.Error("Expected swlExceed to be denied")
	}
	_ = now
}

func TestMemory_BoundedMaxEntries(t *testing.T) {
	m := NewMemoryWithConfig(MemoryConfig{
		CleanupInterval: time.Minute,
		MaxEntries:      128, // 2 entries per shard across 64 shards
	})
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	for i := 0; i < 500; i++ {
		key := fmt.Sprintf("flood-ip-%d", i)
		if _, err := m.AllowFixedWindow(ctx, key, 10, time.Minute, 1, time.Minute); err != nil {
			t.Fatalf("AllowFixedWindow failed: %v", err)
		}
	}

	totalStored := 0
	for _, s := range m.shards {
		s.mu.Lock()
		totalStored += len(s.data)
		s.mu.Unlock()
	}
	if totalStored > 128 {
		t.Fatalf("expected bounded entries <= 128, got %d", totalStored)
	}
}

func TestMemory_ShardCacheLinePadding(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-byte cache-line padding check applies to 64-bit architectures")
	}
	if got := unsafe.Sizeof(shard{}); got != 64 {
		t.Fatalf("expected shard size to equal 64 bytes (single cache line), got %d", got)
	}
}

func TestMemory_HardeningRegressions(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	// Nil state rejected.
	if err := m.Set(t.Context(), "k", nil, time.Minute); err == nil {
		t.Errorf("expected error for nil state in Set")
	}

	// Canceled context rejected across Get/Set/Increment/Reset.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Get(canceled, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("Get canceled err = %v, want context.Canceled", err)
	}
	if err := m.Set(canceled, "k", &State{}, time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("Set canceled err = %v, want context.Canceled", err)
	}
	if _, err := m.Increment(canceled, "k", time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("Increment canceled err = %v, want context.Canceled", err)
	}
	if err := m.Reset(canceled, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("Reset canceled err = %v, want context.Canceled", err)
	}

	// Tiny positive rate and NaN/Inf rates must not overflow duration or poison tokens.
	ctx := t.Context()
	if res, err := m.AllowTokenBucket(ctx, "tiny", 1e-20, 1, 1, time.Minute); err != nil || !res.Allowed {
		t.Fatalf("tiny rate seed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowTokenBucket(ctx, "tiny", 1e-20, 1, 1, time.Minute); err != nil || res.Allowed || res.RetryAfter != time.Duration(math.MaxInt64) {
		t.Fatalf("tiny rate denied should clamp RetryAfter to MaxInt64, got res=%+v err=%v", res, err)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		res, err := m.AllowTokenBucket(ctx, "badrate", bad, 2, 1, time.Second)
		if err != nil || res.Remaining < 0 || res.RetryAfter < 0 {
			t.Fatalf("bad rate %v caused invalid result: res=%+v err=%v", bad, res, err)
		}
		sh := m.getShard("badrate")
		sh.mu.Lock()
		tok := sh.data[entryKey{"badrate", kindTokenBucket}].tokens
		sh.mu.Unlock()
		if math.IsNaN(tok) || math.IsInf(tok, 0) {
			t.Fatalf("bad rate %v poisoned stored tokens: %v", bad, tok)
		}
	}

	// SlidingWindowLog enforces window floor on expiresAt and clears evicted slice tails.
	if res, err := m.AllowSlidingWindowLog(ctx, "swl_floor", 1, 100*time.Millisecond, 1, time.Millisecond); err != nil || !res.Allowed {
		t.Fatalf("swl_floor first: res=%+v err=%v", res, err)
	}
	time.Sleep(20 * time.Millisecond) // > ttl(1ms), < window(100ms)
	if res, err := m.AllowSlidingWindowLog(ctx, "swl_floor", 1, 100*time.Millisecond, 1, time.Millisecond); err != nil || res.Allowed {
		t.Fatalf("expected swl_floor entry to stay active for window duration, got res=%+v err=%v", res, err)
	}
	// Trigger binary search eviction and confirm tail entries are cleared.
	if res, err := m.AllowSlidingWindowLog(ctx, "swl_clear", 3, 25*time.Millisecond, 2, time.Minute); err != nil || !res.Allowed {
		t.Fatalf("swl_clear seed: res=%+v err=%v", res, err)
	}
	time.Sleep(35 * time.Millisecond)
	if res, err := m.AllowSlidingWindowLog(ctx, "swl_clear", 3, 25*time.Millisecond, 1, time.Minute); err != nil || !res.Allowed {
		t.Fatalf("swl_clear post-expiry: res=%+v err=%v", res, err)
	}
	sh := m.getShard("swl_clear")
	sh.mu.Lock()
	entry := sh.data[entryKey{"swl_clear", kindSlidingLog}]
	fullSlice := entry.requests[:cap(entry.requests)]
	for i := len(entry.requests); i < len(fullSlice); i++ {
		if !fullSlice[i].IsZero() {
			sh.mu.Unlock()
			t.Fatalf("expected evicted tail slot %d to be zeroed by clear()", i)
		}
	}
	sh.mu.Unlock()

	// SlidingWindowLog with window <= 0 clamps safely to 1ms.
	if res, err := m.AllowSlidingWindowLog(ctx, "swl_zero_win", 1, 0, 1, time.Second); err != nil || !res.Allowed {
		t.Fatalf("swl_zero_win: res=%+v err=%v", res, err)
	}

	// TokenBucket denied on arrival does not retain an entry, and denied without refill does not extend TTL.
	if res, err := m.AllowTokenBucket(ctx, "tb_denied_new", 1, 1, 5, time.Minute); err != nil || res.Allowed {
		t.Fatalf("tb_denied_new: res=%+v err=%v", res, err)
	}
	newSh := m.getShard("tb_denied_new")
	newSh.mu.Lock()
	_, exists := newSh.data[entryKey{"tb_denied_new", kindTokenBucket}]
	newSh.mu.Unlock()
	if exists {
		t.Fatalf("expected brand-new denied TokenBucket key not to be retained")
	}

	if res, err := m.AllowTokenBucket(ctx, "tb_no_extend", 1, 1, 1, 30*time.Second); err != nil || !res.Allowed {
		t.Fatalf("tb_no_extend seed: res=%+v err=%v", res, err)
	}
	extSh := m.getShard("tb_no_extend")
	extSh.mu.Lock()
	origExpiry := extSh.data[entryKey{"tb_no_extend", kindTokenBucket}].expiresAt
	extSh.mu.Unlock()
	if res, err := m.AllowTokenBucket(ctx, "tb_no_extend", 1, 1, 1, 10*time.Minute); err != nil || res.Allowed {
		t.Fatalf("tb_no_extend denied: res=%+v err=%v", res, err)
	}
	extSh.mu.Lock()
	afterExpiry := extSh.data[entryKey{"tb_no_extend", kindTokenBucket}].expiresAt
	extSh.mu.Unlock()
	if afterExpiry.After(origExpiry) {
		t.Fatalf("denied TokenBucket request extended expiresAt from %v to %v", origExpiry, afterExpiry)
	}
}

func TestMemory_Int64OverflowProtection(t *testing.T) {
	m := NewMemory()
	defer func() { _ = m.Close() }()

	ctx := context.Background()

	// Seed count = 1, then request math.MaxInt64: must NOT overflow int64 to negative and allow.
	if res, err := m.AllowFixedWindow(ctx, "fw_ovf", 10, time.Minute, 1, time.Minute); err != nil || !res.Allowed {
		t.Fatalf("seed AllowFixedWindow failed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowFixedWindow(ctx, "fw_ovf", 10, time.Minute, math.MaxInt64, time.Minute); err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost to be denied in fixed window, got res=%+v err=%v", res, err)
	}

	if res, err := m.AllowSlidingWindowCounter(ctx, "swc_ovf", 10, time.Minute, 1, time.Minute); err != nil || !res.Allowed {
		t.Fatalf("seed AllowSlidingWindowCounter failed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowSlidingWindowCounter(ctx, "swc_ovf", 10, time.Minute, math.MaxInt64, time.Minute); err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost to be denied in sliding window counter, got res=%+v err=%v", res, err)
	}

	if res, err := m.AllowSlidingWindowLog(ctx, "swl_ovf", 10, time.Minute, 1, time.Minute); err != nil || !res.Allowed {
		t.Fatalf("seed AllowSlidingWindowLog failed: res=%+v err=%v", res, err)
	}
	if res, err := m.AllowSlidingWindowLog(ctx, "swl_ovf", 10, time.Minute, math.MaxInt64, time.Minute); err != nil || res.Allowed {
		t.Fatalf("expected MaxInt64 cost to be denied in sliding window log, got res=%+v err=%v", res, err)
	}
}

func FuzzMemoryStore(f *testing.F) {
	f.Add("user:1", int64(1), int64(5), int64(1000), int64(2000))
	f.Add("", int64(0), int64(0), int64(0), int64(-10))
	f.Add("hot-key", int64(math.MaxInt64), int64(10), int64(-500), int64(500))
	f.Add("tenant:{42}", int64(2), int64(1), int64(0), int64(0))

	m := NewMemoryWithConfig(MemoryConfig{
		CleanupInterval: time.Minute,
		MaxEntries:      64,
	})
	defer func() { _ = m.Close() }()

	ctx := context.Background()
	f.Fuzz(func(t *testing.T, key string, n, limit, windowMs, ttlMs int64) {
		if n <= 0 || limit <= 0 {
			return
		}
		if windowMs > 86400_000 {
			windowMs = 86400_000
		}
		if ttlMs > 86400_000 {
			ttlMs = 86400_000
		}
		window := time.Duration(windowMs) * time.Millisecond
		ttl := time.Duration(ttlMs) * time.Millisecond

		tbRes, err := m.AllowTokenBucket(ctx, key, 10, limit, n, ttl)
		if err != nil {
			t.Fatalf("AllowTokenBucket err: %v", err)
		}
		if tbRes.Remaining < 0 || tbRes.RetryAfter < 0 {
			t.Fatalf("invalid TB result: %+v", tbRes)
		}

		fwRes, err := m.AllowFixedWindow(ctx, key, limit, window, n, ttl)
		if err != nil {
			t.Fatalf("AllowFixedWindow err: %v", err)
		}
		if fwRes.Remaining < 0 || fwRes.RetryAfter < 0 {
			t.Fatalf("invalid FW result: %+v", fwRes)
		}

		swcRes, err := m.AllowSlidingWindowCounter(ctx, key, limit, window, n, ttl)
		if err != nil {
			t.Fatalf("AllowSlidingWindowCounter err: %v", err)
		}
		if swcRes.Remaining < 0 || swcRes.RetryAfter < 0 {
			t.Fatalf("invalid SWC result: %+v", swcRes)
		}

		if n <= 1000 {
			swlRes, err := m.AllowSlidingWindowLog(ctx, key, limit, window, n, ttl)
			if err != nil {
				t.Fatalf("AllowSlidingWindowLog err: %v", err)
			}
			if swlRes.Remaining < 0 || swlRes.RetryAfter < 0 {
				t.Fatalf("invalid SWL result: %+v", swlRes)
			}
		}
	})
}
