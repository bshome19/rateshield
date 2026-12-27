package store

import (
	"context"
	"hash/maphash"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	numShards       = 64
	evictSampleSize = 32
	maxDurationSecs = float64(math.MaxInt64) / float64(time.Second)
)

func isValidPositiveRate(rate float64) bool {
	return rate > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0)
}

func secondsToDuration(secs float64) time.Duration {
	if secs <= 0 || math.IsNaN(secs) {
		return 0
	}
	if secs >= maxDurationSecs || math.IsInf(secs, 1) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(secs * float64(time.Second))
}

// tokenWait returns how long a bucket with fewer than n tokens needs to refill to n. Rounding can make the
// computed time a nanosecond or so too short, so it is checked with the calculation that refills the bucket.
func tokenWait(tokens, n, rate float64) time.Duration {
	wait := secondsToDuration((n - tokens) / rate)
	for step := time.Duration(1); tokens+wait.Seconds()*rate < n && wait < math.MaxInt64-step; step *= 2 {
		wait += step
	}
	return wait
}

// MemoryConfig configures the sharded in-memory rate-limit store.
type MemoryConfig struct {
	// CleanupInterval controls how frequently expired keys are swept (default: 30s).
	CleanupInterval time.Duration

	// MaxEntries optionally caps total retained keys across all 64 shards (<= 0 means unlimited).
	// A key used by several algorithms counts once per algorithm.
	// Because capacity is split evenly with a floor of 1 entry per shard, values in 1..63 enforce
	// an effective cap of 64 entries. When full, up to 32 sampled entries are inspected in O(1):
	// expired keys are reclaimed first, followed by the earliest-expiring sampled key.
	//
	// A client whose key is removed starts again with its full limit, even if it was being blocked. Set
	// MaxEntries well above the number of keys you expect within the TTL (1 hour by default with
	// rateshield.New) or the window, whichever is longer, so that a client with many addresses can't easily
	// fill the store.
	MaxEntries int
}

// Memory is a high-performance, sharded in-memory implementation of Store.
type Memory struct {
	shards          [numShards]*shard
	seed            maphash.Seed
	maxPerShard     int
	cleanupInterval time.Duration
	closeCh         chan struct{}
	closeOnce       sync.Once
	cleanupWG       sync.WaitGroup
}

// entryKind separates the state of each algorithm so that limiters using different
// algorithms on the same key cannot corrupt each other (Redis uses key suffixes for this).
type entryKind uint8

const (
	kindTokenBucket entryKind = iota
	kindFixedWindow
	kindSlidingCounter
	kindSlidingLog
	numKinds
)

type entryKey struct {
	key  string
	kind entryKind
}

type shard struct {
	mu   sync.Mutex
	data map[entryKey]*memEntry
	_    [48]byte // Cache line padding: Mutex(8) + map-ptr(8) = 16 bytes; 64 - 16 = 48 to fill cache line
}

type memEntry struct {
	tokens    float64
	lastUpd   time.Time
	count     int64
	prevCount int64
	windowNum int64
	requests  []time.Time
	expiresAt time.Time
}

// NewMemory creates a new sharded in-memory store with default cleanup settings.
func NewMemory() *Memory {
	return NewMemoryWithConfig(MemoryConfig{})
}

// NewMemoryWithConfig creates a new sharded in-memory store with explicit cleanup and capacity limits.
func NewMemoryWithConfig(cfg MemoryConfig) *Memory {
	interval := cfg.CleanupInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}

	maxPerShard := 0
	if cfg.MaxEntries > 0 {
		maxPerShard = (cfg.MaxEntries-1)/numShards + 1
	}

	m := &Memory{
		seed:            maphash.MakeSeed(),
		maxPerShard:     maxPerShard,
		cleanupInterval: interval,
		closeCh:         make(chan struct{}),
	}
	for i := 0; i < numShards; i++ {
		m.shards[i] = &shard{
			data: make(map[entryKey]*memEntry),
		}
	}

	m.cleanupWG.Add(1)
	go m.cleanup()

	return m
}

// ensureCapacityLocked enforces the per-shard cap in O(1) using Redis-style
// randomized sampling (relying on Go's randomized map iteration order).
func (m *Memory) ensureCapacityLocked(s *shard, now time.Time) {
	if m.maxPerShard <= 0 || len(s.data) < m.maxPerShard {
		return
	}

	var oldestKey entryKey
	var oldestExpiry time.Time
	hasOldest := false
	checked := 0
	evictedExpired := false

	for k, entry := range s.data {
		if now.After(entry.expiresAt) {
			delete(s.data, k)
			evictedExpired = true
		} else if !hasOldest || entry.expiresAt.Before(oldestExpiry) {
			oldestKey = k
			oldestExpiry = entry.expiresAt
			hasOldest = true
		}
		checked++
		if checked >= evictSampleSize {
			break
		}
	}

	if evictedExpired || len(s.data) < m.maxPerShard {
		return
	}
	if hasOldest {
		delete(s.data, oldestKey)
	}
}

// insert stores a new entry. It copies the key, which may be a slice of a much larger string, such as a
// request's URL, that would otherwise stay in memory as long as the entry.
func (s *shard) insert(k entryKey, e *memEntry) {
	k.key = strings.Clone(k.key)
	s.data[k] = e
}

func (m *Memory) getShard(key string) *shard {
	idx := maphash.String(m.seed, key) & (numShards - 1)
	return m.shards[idx]
}

// Reset removes the state for a key.
func (m *Memory) Reset(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s := m.getShard(key)
	s.mu.Lock()
	defer s.mu.Unlock()

	for kind := entryKind(0); kind < numKinds; kind++ {
		delete(s.data, entryKey{key, kind})
	}
	return nil
}

// Close stops the cleanup goroutine and waits for it to exit.
// Concurrent callers block in sync.Once.Do until shutdown completes.
func (m *Memory) Close() error {
	m.closeOnce.Do(func() {
		close(m.closeCh)
		m.cleanupWG.Wait()
	})
	return nil
}

// AllowTokenBucket performs an atomic token bucket evaluation.
func (m *Memory) AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	key, rate, capacity, n, ttl := req.Key, req.Rate, req.Capacity, req.Cost, req.TTL
	s := m.getShard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	ek := entryKey{key, kindTokenBucket}

	now := time.Now()
	validRate := isValidPositiveRate(rate)
	e, ok := s.data[ek]
	isNew := false
	switch {
	case !ok || now.After(e.expiresAt):
		if !ok {
			m.ensureCapacityLocked(s, now)
		}
		e = &memEntry{
			tokens:  float64(capacity),
			lastUpd: now,
		}
		s.insert(ek, e)
		isNew = true
	case e.lastUpd.IsZero():
		e.tokens = float64(capacity)
		e.lastUpd = now
	case validRate:
		elapsed := now.Sub(e.lastUpd).Seconds()
		if elapsed > 0 {
			e.tokens += elapsed * rate
			if e.tokens > float64(capacity) {
				e.tokens = float64(capacity)
			}
			e.lastUpd = now
		}
	}

	allowed := e.tokens >= float64(n)
	if allowed {
		e.tokens -= float64(n)
		e.expiresAt = now.Add(ttl)
	} else if isNew {
		// Mirror Redis tbScript: do not retain a brand-new entry for a request denied on arrival.
		delete(s.data, ek)
	}

	remaining := int64(e.tokens)
	if remaining < 0 {
		remaining = 0
	}

	var retryAfter time.Duration
	if !allowed {
		if !validRate {
			if ttl > 0 {
				retryAfter = ttl
			}
		} else {
			retryAfter = tokenWait(e.tokens, float64(n), rate)
		}
	}

	var resetAt time.Time
	if !validRate {
		resetAt = now.Add(ttl)
	} else {
		missingTokens := float64(capacity) - e.tokens
		if missingTokens < 0 {
			missingTokens = 0
		}
		resetAt = now.Add(secondsToDuration(missingTokens / rate))
	}

	return EvalResult{
		Allowed:    allowed,
		Remaining:  remaining,
		ResetAt:    resetAt,
		RetryAfter: retryAfter,
	}, nil
}

// AllowFixedWindow performs an atomic fixed window evaluation.
func (m *Memory) AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	key, limit, window, n, ttl := req.Key, req.Limit, req.Window, req.Cost, req.TTL
	s := m.getShard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	ek := entryKey{key, kindFixedWindow}

	now := time.Now()
	windowMs := window.Milliseconds()
	if windowMs <= 0 {
		windowMs = 1
	}
	currentWindowNum := now.UnixMilli() / windowMs
	windowEnd := time.UnixMilli((currentWindowNum + 1) * windowMs)

	e, ok := s.data[ek]
	if !ok || now.After(e.expiresAt) {
		if !ok {
			m.ensureCapacityLocked(s, now)
		}
		e = &memEntry{
			count:     0,
			windowNum: currentWindowNum,
			lastUpd:   now,
		}
		s.insert(ek, e)
	} else if e.windowNum != currentWindowNum {
		e.count = 0
		e.windowNum = currentWindowNum
		e.lastUpd = now
	}

	expiry := windowEnd.Add(window)
	if ttl > 0 {
		if ttlExp := now.Add(ttl); ttlExp.After(expiry) {
			expiry = ttlExp
		}
	}
	e.expiresAt = expiry

	allowed := n <= limit && e.count <= limit-n
	if allowed {
		e.count += n
	}

	remaining := limit - e.count
	if remaining < 0 {
		remaining = 0
	}

	var retryAfter time.Duration
	if !allowed {
		retryAfter = windowEnd.Sub(now)
		if retryAfter < 0 {
			retryAfter = 0
		}
	}

	return EvalResult{
		Allowed:    allowed,
		Remaining:  remaining,
		ResetAt:    windowEnd,
		RetryAfter: retryAfter,
	}, nil
}

// slidingCounterRetryMs returns the shortest wait after which a denied sliding window counter
// request of cost n would be admitted, assuming no other traffic. A cost above limit can never be
// admitted, so it reports the remainder of the window. Keep in sync with swcScript in store/redis.
func slidingCounterRetryMs(prev, curr, limit, n, windowMs, elapsedMs int64) int64 {
	if n > limit {
		return windowMs - elapsedMs
	}

	// Admission needs floor(weighted + curr) <= limit-n, where weighted decays linearly to zero.
	room := limit - n
	decaying, fixed, wait := prev, curr, -elapsedMs
	if curr > room {
		// Not possible in this window: wait for the next one, where curr is what decays.
		decaying, fixed, wait = curr, 0, windowMs-elapsedMs
	}
	if decaying <= 0 {
		return max(wait, 1)
	}

	// The boundary lies at or just after this estimate. Settle rounding by testing candidates
	// with the exact expression that admission evaluates.
	at := int64(math.Floor(float64(windowMs) * (1 - (float64(room-fixed)+1)/float64(decaying))))
	at = min(max(at, 0), windowMs)
	for i := 0; i < 2 && at < windowMs; i++ {
		if int64(float64(decaying)*(1-float64(at)/float64(windowMs))+float64(fixed)) <= room {
			break
		}
		at++
	}
	return max(wait+at, 1)
}

// AllowSlidingWindowCounter performs an atomic sliding window counter evaluation (Cloudflare style).
func (m *Memory) AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	key, limit, window, n, ttl := req.Key, req.Limit, req.Window, req.Cost, req.TTL
	s := m.getShard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	ek := entryKey{key, kindSlidingCounter}

	now := time.Now()
	windowMs := window.Milliseconds()
	if windowMs <= 0 {
		windowMs = 1
	}
	currentWindowNum := now.UnixMilli() / windowMs
	windowStartMs := currentWindowNum * windowMs
	windowEnd := time.UnixMilli((currentWindowNum + 1) * windowMs)

	e, ok := s.data[ek]
	if !ok || now.After(e.expiresAt) {
		if !ok {
			m.ensureCapacityLocked(s, now)
		}
		e = &memEntry{
			count:     0,
			prevCount: 0,
			windowNum: currentWindowNum,
			lastUpd:   now,
		}
		s.insert(ek, e)
	} else if e.windowNum != currentWindowNum {
		if currentWindowNum == e.windowNum+1 {
			e.prevCount = e.count
		} else {
			e.prevCount = 0
		}
		e.count = 0
		e.windowNum = currentWindowNum
		e.lastUpd = now
	}

	expiry := windowEnd.Add(window)
	if ttl > 0 {
		if ttlExp := now.Add(ttl); ttlExp.After(expiry) {
			expiry = ttlExp
		}
	}
	e.expiresAt = expiry

	timeIntoWindowMs := now.UnixMilli() - windowStartMs
	weight := 1.0 - (float64(timeIntoWindowMs) / float64(windowMs))
	if weight < 0 {
		weight = 0
	}

	estimatedCount := int64(float64(e.prevCount)*weight + float64(e.count))
	allowed := n <= limit && estimatedCount <= limit-n
	if allowed {
		e.count += n
		estimatedCount += n
	}

	remaining := limit - estimatedCount
	if remaining < 0 {
		remaining = 0
	}

	var retryAfter time.Duration
	if !allowed {
		retryMs := slidingCounterRetryMs(e.prevCount, e.count, limit, n, windowMs, timeIntoWindowMs)
		retryAfter = time.Duration(min(retryMs, math.MaxInt64/int64(time.Millisecond))) * time.Millisecond
	}

	return EvalResult{
		Allowed:    allowed,
		Remaining:  remaining,
		ResetAt:    windowEnd,
		RetryAfter: retryAfter,
	}, nil
}

// AllowSlidingWindowLog performs an atomic sliding window log evaluation.
// Note: a very large single request cost appends that many timestamps under the shard lock.
func (m *Memory) AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	if req.Cost < 1 {
		return EvalResult{}, ErrInvalidCost
	}
	key, limit, window, n, ttl := req.Key, req.Limit, req.Window, req.Cost, req.TTL
	s := m.getShard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	ek := entryKey{key, kindSlidingLog}

	now := time.Now()
	if window <= 0 {
		window = time.Millisecond
	}
	windowStart := now.Add(-window)

	e, ok := s.data[ek]
	if !ok || now.After(e.expiresAt) {
		if !ok {
			m.ensureCapacityLocked(s, now)
		}
		e = &memEntry{
			requests: make([]time.Time, 0, 16),
			lastUpd:  now,
		}
		s.insert(ek, e)
	}

	effectiveTTL := ttl
	if effectiveTTL < window {
		effectiveTTL = window
	}
	e.expiresAt = now.Add(effectiveTTL)

	// Timestamps are appended chronologically; binary search finds the first unexpired entry in O(log N).
	cutoff := sort.Search(len(e.requests), func(i int) bool {
		return e.requests[i].After(windowStart)
	})
	if cutoff > 0 {
		// Re-slice to remove expired timestamps, clear evicted tails to release *time.Location
		// pointers for GC, and release large backing arrays if emptied.
		rem := len(e.requests) - cutoff
		if rem == 0 && cap(e.requests) > 64 {
			e.requests = make([]time.Time, 0, 16)
		} else {
			copy(e.requests, e.requests[cutoff:])
			clear(e.requests[rem:])
			e.requests = e.requests[:rem]
		}
	}

	currentCount := int64(len(e.requests))
	allowed := n <= limit && currentCount <= limit-n

	if allowed {
		for i := int64(0); i < n; i++ {
			e.requests = append(e.requests, now)
		}
		currentCount += n
	}

	remaining := limit - currentCount
	if remaining < 0 {
		remaining = 0
	}

	var resetAt time.Time
	var retryAfter time.Duration
	if len(e.requests) > 0 {
		resetAt = e.requests[len(e.requests)-1].Add(window)
		if !allowed {
			var neededToExpire int
			if n > limit {
				neededToExpire = len(e.requests) + 1
			} else {
				// Since !allowed and n <= limit, 1 <= currentCount-(limit-n) <= len(e.requests).
				neededToExpire = int(currentCount - (limit - n))
			}
			if neededToExpire <= len(e.requests) {
				retryAfter = e.requests[neededToExpire-1].Add(window).Sub(now)
			} else {
				retryAfter = window
			}
			if retryAfter < 0 {
				retryAfter = 0
			}
		}
	} else {
		resetAt = now
	}

	return EvalResult{
		Allowed:    allowed,
		Remaining:  remaining,
		ResetAt:    resetAt,
		RetryAfter: retryAfter,
	}, nil
}

func (m *Memory) cleanup() {
	defer m.cleanupWG.Done()
	ticker := time.NewTicker(m.cleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			m.removeExpired()
		case <-m.closeCh:
			return
		}
	}
}

func (m *Memory) removeExpired() {
	now := time.Now()
	for i := 0; i < numShards; i++ {
		s := m.shards[i]
		s.mu.Lock()
		hadEntries := len(s.data) > 0
		for key, e := range s.data {
			if now.After(e.expiresAt) {
				delete(s.data, key)
			}
		}
		if hadEntries && len(s.data) == 0 {
			s.data = make(map[entryKey]*memEntry)
		}
		s.mu.Unlock()
	}
}
