// Package redis provides a Redis-backed atomic storage backend for rateshield.
// It uses Redis Cluster hash tags ({key}) to prevent CROSSSLOT errors and derives
// authoritative timestamps from Redis TIME inside Lua scripts to avoid clock skew.
package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bshome19/rateshield/store"
	goredis "github.com/redis/go-redis/v9"
)

const (
	fnvOffset64 = 14695981039346656037
	fnvPrime64  = 1099511628211
)

// Redis is a Redis-backed atomic implementation of store.Store for distributed rate limiting.
type Redis struct {
	client          goredis.UniversalClient
	prefix          string
	skipCloseClient bool
	closeOnce       sync.Once
	closeErr        error

	tbScript  *goredis.Script
	fwScript  *goredis.Script
	swcScript *goredis.Script
	swlScript *goredis.Script
}

// Config holds the configuration for a Redis store.
type Config struct {
	// Client is the Redis client instance (*redis.Client, *redis.ClusterClient, or *redis.Ring).
	Client goredis.UniversalClient

	// Prefix is the key prefix for all rate limit keys (default: "rateshield:").
	// Avoid placing "{...}" hash tags in Prefix unless you intentionally want all keys on one Redis Cluster slot.
	Prefix string

	// SkipCloseClient prevents Close() from closing Client when the caller manages Client's lifecycle.
	SkipCloseClient bool
}

// New creates a new Redis-backed store.
func New(cfg Config) (*Redis, error) {
	if cfg.Client == nil {
		return nil, errors.New("redis client is required")
	}

	prefix := cfg.Prefix
	if prefix == "" {
		prefix = "rateshield:"
	}

	tbScript := goredis.NewScript(`
		local key = KEYS[1]
		local rate = tonumber(ARGV[1])
		local capacity = tonumber(ARGV[2])
		local requested = tonumber(ARGV[3])
		local ttlMs = tonumber(ARGV[4])

		-- Lua 5.1 numbers are IEEE-754 doubles (exact up to 2^53). Unix milliseconds (~1.7e12)
		-- are well within exact precision; do not switch to microseconds/nanoseconds without string handling.
		local t = redis.call('TIME')
		local now = (tonumber(t[1]) * 1000) + math.floor(tonumber(t[2]) / 1000)

		local data = redis.call('HMGET', key, 'tokens', 'last_update')
		local current_tokens = tonumber(data[1])
		local last_update = tonumber(data[2])
		local is_new = false
		local refilled = false

		if current_tokens == nil or last_update == nil then
			current_tokens = capacity
			last_update = now
			is_new = true
		else
			local elapsed = (now - last_update) / 1000
			if elapsed > 0 then
				local new_tokens = current_tokens + (elapsed * rate)
				if new_tokens > capacity then
					new_tokens = capacity
				end
				if new_tokens > current_tokens then
					current_tokens = new_tokens
					refilled = true
				end
				last_update = now
			end
		end

		local allowed = 0
		if current_tokens >= requested then
			current_tokens = current_tokens - requested
			allowed = 1
		end

		-- Avoid HSET/PEXPIRE write amplification and indefinite TTL extension when denied without refill.
		if allowed == 1 then
			redis.call('HSET', key, 'tokens', current_tokens, 'last_update', last_update)
			redis.call('PEXPIRE', key, ttlMs)
		elseif not is_new and refilled then
			redis.call('HSET', key, 'tokens', current_tokens, 'last_update', last_update)
		end

		local remaining = math.floor(current_tokens)
		if remaining < 0 then remaining = 0 end

		local maxDurationMs = 9223372036854 -- math.MaxInt64 / 1e6; exact in Lua 5.1 IEEE-754 double (< 2^53)

		local retry_after_ms = 0
		if allowed == 0 and rate > 0 then
			local needed = requested - current_tokens
			retry_after_ms = math.ceil((needed / rate) * 1000)
			if retry_after_ms ~= retry_after_ms or retry_after_ms > maxDurationMs then
				retry_after_ms = maxDurationMs
			elseif retry_after_ms < 0 then
				retry_after_ms = 0
			end
		end

		local reset_after_ms = 0
		if rate > 0 then
			local missing_tokens = capacity - current_tokens
			if missing_tokens < 0 then missing_tokens = 0 end
			reset_after_ms = math.ceil((missing_tokens / rate) * 1000)
			if reset_after_ms ~= reset_after_ms or reset_after_ms > maxDurationMs then
				reset_after_ms = maxDurationMs
			elseif reset_after_ms < 0 then
				reset_after_ms = 0
			end
		end

		return {allowed, remaining, reset_after_ms, retry_after_ms}
	`)

	fwScript := goredis.NewScript(`
		local key = KEYS[1]
		local limit = tonumber(ARGV[1])
		local windowMs = tonumber(ARGV[2])
		local requested = tonumber(ARGV[3])
		local ttlMs = tonumber(ARGV[4])

		-- Lua 5.1 numbers are IEEE-754 doubles (exact up to 2^53). Unix milliseconds (~1.7e12)
		-- are well within exact precision; do not switch to microseconds/nanoseconds without string handling.
		local t = redis.call('TIME')
		local now = (tonumber(t[1]) * 1000) + math.floor(tonumber(t[2]) / 1000)

		local windowNum = math.floor(now / windowMs)
		local windowKey = key .. ":fw:" .. windowNum
		local windowEndMs = (windowNum + 1) * windowMs

		local expireMs = windowMs * 2
		if ttlMs > expireMs then expireMs = ttlMs end

		local count = tonumber(redis.call('GET', windowKey) or "0")
		local allowed = 0
		if requested <= limit and count <= (limit - requested) then
			allowed = 1
			count = redis.call('INCRBY', windowKey, requested)
			if count == requested or redis.call('PTTL', windowKey) == -1 then
				redis.call('PEXPIRE', windowKey, expireMs)
			end
		end

		local remaining = limit - count
		if remaining < 0 then remaining = 0 end

		local reset_after_ms = windowEndMs - now
		if reset_after_ms < 0 then reset_after_ms = 0 end

		local retry_after_ms = 0
		if allowed == 0 then
			retry_after_ms = reset_after_ms
		end

		return {allowed, remaining, reset_after_ms, retry_after_ms}
	`)

	swcScript := goredis.NewScript(`
		local key = KEYS[1]
		local limit = tonumber(ARGV[1])
		local windowMs = tonumber(ARGV[2])
		local requested = tonumber(ARGV[3])
		local ttlMs = tonumber(ARGV[4])

		-- Lua 5.1 numbers are IEEE-754 doubles (exact up to 2^53). Unix milliseconds (~1.7e12)
		-- are well within exact precision; do not switch to microseconds/nanoseconds without string handling.
		local t = redis.call('TIME')
		local now = (tonumber(t[1]) * 1000) + math.floor(tonumber(t[2]) / 1000)

		local currWinNum = math.floor(now / windowMs)
		local prevWinNum = currWinNum - 1
		local currKey = key .. ":swc:" .. currWinNum
		local prevKey = key .. ":swc:" .. prevWinNum

		local expireMs = windowMs * 2
		if ttlMs > expireMs then expireMs = ttlMs end

		local currCount = tonumber(redis.call('GET', currKey) or "0")
		local prevCount = tonumber(redis.call('GET', prevKey) or "0")

		local winStartMs = currWinNum * windowMs
		local timeInWinMs = now - winStartMs
		local weight = 1.0 - (timeInWinMs / windowMs)
		if weight < 0 then weight = 0 end

		local estimated = math.floor(prevCount * weight + currCount)
		local allowed = 0
		if requested <= limit and estimated <= (limit - requested) then
			allowed = 1
			currCount = redis.call('INCRBY', currKey, requested)
			if currCount == requested or redis.call('PTTL', currKey) == -1 then
				redis.call('PEXPIRE', currKey, expireMs)
			end
			estimated = estimated + requested
		end

		local remaining = limit - estimated
		if remaining < 0 then remaining = 0 end

		local windowEndMs = (currWinNum + 1) * windowMs
		local reset_after_ms = windowEndMs - now
		if reset_after_ms < 0 then reset_after_ms = 0 end

		local retry_after_ms = 0
		if allowed == 0 then
			retry_after_ms = reset_after_ms
			if requested <= limit then
				-- Shortest wait until the same request is admitted, assuming no other traffic.
				-- Keep in sync with slidingCounterRetryMs in store/memory.go.
				local room = limit - requested
				local decaying, fixed, wait = prevCount, currCount, -timeInWinMs
				if currCount > room then
					-- Not possible in this window: wait for the next one, where currCount decays.
					decaying, fixed, wait = currCount, 0, reset_after_ms
				end
				local at = 0
				if decaying > 0 then
					-- The boundary lies at or just after this estimate. Settle rounding by testing
					-- candidates with the exact expression that admission evaluates.
					at = math.floor(windowMs * (1 - (room - fixed + 1) / decaying))
					at = math.min(math.max(at, 0), windowMs)
					for _ = 1, 2 do
						if at >= windowMs or math.floor(decaying * (1.0 - (at / windowMs)) + fixed) <= room then
							break
						end
						at = at + 1
					end
				end
				retry_after_ms = math.max(wait + at, 1)
			end
		end

		return {allowed, remaining, reset_after_ms, retry_after_ms}
	`)

	swlScript := goredis.NewScript(`
		local key = KEYS[1]
		local limit = tonumber(ARGV[1])
		local windowMs = tonumber(ARGV[2])
		local requested = tonumber(ARGV[3])
		local ttlMs = tonumber(ARGV[4])

		-- Lua 5.1 numbers are IEEE-754 doubles (exact up to 2^53). Unix milliseconds (~1.7e12)
		-- are well within exact precision; do not switch to microseconds/nanoseconds without string handling.
		local t = redis.call('TIME')
		local now = (tonumber(t[1]) * 1000) + math.floor(tonumber(t[2]) / 1000)

		if ttlMs < windowMs then ttlMs = windowMs end

		local logKey = key .. ":swl"
		local minScore = now - windowMs

		redis.call('ZREMRANGEBYSCORE', logKey, '-inf', minScore)

		local count = redis.call('ZCARD', logKey)
		local allowed = 0
		if requested <= limit and count <= (limit - requested) then
			allowed = 1
			local seqKey = logKey .. ':seq'
			local endSeq = redis.call('INCRBY', seqKey, requested)
			local startSeq = endSeq - requested + 1
			for i = 0, requested - 1 do
				redis.call('ZADD', logKey, now, now .. '-' .. (startSeq + i))
			end
			redis.call('PEXPIRE', logKey, ttlMs)
			redis.call('PEXPIRE', seqKey, ttlMs)
			count = count + requested
		end

		local remaining = limit - count
		if remaining < 0 then remaining = 0 end

		local retry_after_ms = 0
		if allowed == 0 then
			if requested > limit then
				retry_after_ms = windowMs
			else
				-- Since !allowed and requested <= limit, 1 <= count-(limit-requested) <= count.
				local needed_to_expire = count - (limit - requested)
				if needed_to_expire < 1 then needed_to_expire = 1 end
				local oldest = redis.call('ZRANGE', logKey, needed_to_expire - 1, needed_to_expire - 1, 'WITHSCORES')
				if #oldest > 1 then
					local oldestTime = tonumber(oldest[2])
					retry_after_ms = (oldestTime + windowMs) - now
					if retry_after_ms < 0 then retry_after_ms = 0 end
				else
					retry_after_ms = windowMs
				end
			end
		end

		local reset_after_ms = 0
		local newest = redis.call('ZRANGE', logKey, -1, -1, 'WITHSCORES')
		if #newest > 1 then
			local newestTime = tonumber(newest[2])
			reset_after_ms = (newestTime + windowMs) - now
			if reset_after_ms < 0 then reset_after_ms = 0 end
		end

		return {allowed, remaining, reset_after_ms, retry_after_ms}
	`)

	return &Redis{
		client:          cfg.Client,
		prefix:          prefix,
		skipCloseClient: cfg.SkipCloseClient,
		tbScript:        tbScript,
		fwScript:        fwScript,
		swcScript:       swcScript,
		swlScript:       swlScript,
	}, nil
}

func fnv1aHex(s string) string {
	var h uint64 = fnvOffset64
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime64
	}
	return strconv.FormatUint(h, 16)
}

// baseKey wraps key in a Redis Cluster {hash_tag} so that auxiliary keys
// (:fw:<win>, :swc:<win>, :swl, :swl:seq) always hash to the exact same slot.
func (r *Redis) baseKey(key string) string {
	if strings.ContainsAny(r.prefix, "{}") {
		return r.prefix + key
	}
	if key != "" && !strings.ContainsAny(key, "{}") {
		return r.prefix + "{" + key + "}"
	}
	// Empty keys or keys containing braces use a deterministic hash tag while keeping
	// the raw key verbatim to guarantee slot co-location and prevent key collisions.
	return r.prefix + "{" + fnv1aHex(key) + "}:" + key
}

func escapeGlob(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '*', '?', '[', ']', '\\':
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func clampDurationMs(d time.Duration, fallbackMs int64) int64 {
	if d <= 0 {
		return fallbackMs
	}
	ms := d.Milliseconds()
	if ms < 1 {
		return 1
	}
	return ms
}

// Get retrieves the state for a key.
func (r *Redis) Get(ctx context.Context, key string) (*store.State, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := r.client.Get(ctx, r.baseKey(key)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return &store.State{
			Requests: make([]time.Time, 0),
		}, nil
	}
	if err != nil {
		return nil, err
	}

	var state store.State
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}

	return &state, nil
}

// Set saves the state for a key with a TTL.
func (r *Redis) Set(ctx context.Context, key string, state *store.State, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if state == nil {
		return errors.New("state must not be nil")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}

	return r.client.Set(ctx, r.baseKey(key), data, ttl).Err()
}

// Increment atomically increments the count for a key.
func (r *Redis) Increment(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	fullKey := r.baseKey(key)

	pipe := r.client.Pipeline()
	incr := pipe.Incr(ctx, fullKey)
	pipe.Expire(ctx, fullKey, ttl)

	_, err := pipe.Exec(ctx)
	if err != nil {
		return 0, err
	}

	return incr.Val(), nil
}

func scanMatching(ctx context.Context, client goredis.UniversalClient, pattern string) ([]string, error) {
	var collected []string
	var cursor uint64
	for {
		keys, nextCursor, err := client.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return nil, err
		}
		collected = append(collected, keys...)
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	return collected, nil
}

const unlinkBatchSize = 500

func unlinkKeysInBatches(ctx context.Context, client goredis.UniversalClient, keys []string) error {
	for i := 0; i < len(keys); i += unlinkBatchSize {
		end := i + unlinkBatchSize
		if end > len(keys) {
			end = len(keys)
		}
		if err := client.Unlink(ctx, keys[i:end]...).Err(); err != nil {
			return err
		}
	}
	return nil
}

func scanWindowKeys(ctx context.Context, client goredis.UniversalClient, escapedBase string) ([]string, error) {
	// Scan only known window suffixes (:fw:* and :swc:*) instead of broad ":*" so a
	// prefix containing "{...}" cannot collide with sibling keys (e.g., "user" vs "user:foo").
	fwKeys, err := scanMatching(ctx, client, escapedBase+":fw:*")
	if err != nil {
		return nil, err
	}
	swcKeys, err := scanMatching(ctx, client, escapedBase+":swc:*")
	if err != nil {
		return nil, err
	}
	if len(fwKeys) == 0 && len(swcKeys) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(fwKeys)+len(swcKeys))
	keys = append(keys, fwKeys...)
	keys = append(keys, swcKeys...)
	return keys, nil
}

// Reset removes all state for a key, including auxiliary keys created by different algorithms.
// It uses batched UNLINK for non-blocking memory reclamation. Note that on large Redis Cluster
// or Ring deployments, SCAN traverses every master/shard — avoid calling Reset on hot paths.
func (r *Redis) Reset(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fullKey := r.baseKey(key)
	escapedBase := escapeGlob(fullKey)
	staticKeys := []string{fullKey, fullKey + ":swl", fullKey + ":swl:seq"}

	switch c := r.client.(type) {
	case *goredis.ClusterClient:
		if err := c.ForEachMaster(ctx, func(ctx context.Context, shard *goredis.Client) error {
			keys, err := scanWindowKeys(ctx, shard, escapedBase)
			if err != nil {
				return err
			}
			// Unlink per master inside the callback to avoid CROSSSLOT errors across nodes.
			return unlinkKeysInBatches(ctx, shard, keys)
		}); err != nil {
			return err
		}
		return c.Unlink(ctx, staticKeys...).Err()
	case *goredis.Ring:
		if err := c.ForEachShard(ctx, func(ctx context.Context, shard *goredis.Client) error {
			keys, err := scanWindowKeys(ctx, shard, escapedBase)
			if err != nil {
				return err
			}
			return unlinkKeysInBatches(ctx, shard, keys)
		}); err != nil {
			return err
		}
		return c.Unlink(ctx, staticKeys...).Err()
	default:
		keys, err := scanWindowKeys(ctx, r.client, escapedBase)
		if err != nil {
			return err
		}
		keysToDelete := make([]string, 0, len(keys)+len(staticKeys))
		keysToDelete = append(keysToDelete, staticKeys...)
		keysToDelete = append(keysToDelete, keys...)
		return unlinkKeysInBatches(ctx, r.client, keysToDelete)
	}
}

// Close closes the underlying Redis client idempotently unless SkipCloseClient is enabled.
func (r *Redis) Close() error {
	if r.skipCloseClient {
		return nil
	}
	r.closeOnce.Do(func() {
		r.closeErr = r.client.Close()
	})
	return r.closeErr
}

const maxDurationMs = int64(math.MaxInt64 / int64(time.Millisecond))

func clampMillisToDuration(ms int64) time.Duration {
	if ms <= 0 {
		return 0
	}
	if ms >= maxDurationMs {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}

func parseEvalResult(raw any, now time.Time) (store.EvalResult, error) {
	slice, ok := raw.([]any)
	if !ok || len(slice) < 4 {
		return store.EvalResult{}, fmt.Errorf("invalid redis script result format: %v", raw)
	}

	allowedInt, ok1 := slice[0].(int64)
	remaining, ok2 := slice[1].(int64)
	resetMs, ok3 := slice[2].(int64)
	retryMs, ok4 := slice[3].(int64)

	if !ok1 || !ok2 || !ok3 || !ok4 {
		return store.EvalResult{}, fmt.Errorf("invalid types in redis script result: %v", raw)
	}

	return store.EvalResult{
		Allowed:    allowedInt == 1,
		Remaining:  remaining,
		ResetAt:    now.Add(clampMillisToDuration(resetMs)),
		RetryAfter: clampMillisToDuration(retryMs),
	}, nil
}

// AllowTokenBucket performs an atomic token bucket check in Redis using Lua script and Redis TIME.
func (r *Redis) AllowTokenBucket(ctx context.Context, key string, rate float64, capacity int64, n int64, ttl time.Duration) (store.EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return store.EvalResult{}, err
	}
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return store.EvalResult{}, errors.New("token bucket rate must be finite and positive")
	}
	now := time.Now()
	ttlMs := clampDurationMs(ttl, 3600*1000)
	res, err := r.tbScript.Run(ctx, r.client, []string{r.baseKey(key)},
		rate, capacity, n, ttlMs,
	).Result()
	if err != nil {
		return store.EvalResult{}, err
	}

	return parseEvalResult(res, now)
}

// AllowFixedWindow performs an atomic fixed window check in Redis using Lua script and Redis TIME.
func (r *Redis) AllowFixedWindow(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (store.EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return store.EvalResult{}, err
	}
	now := time.Now()
	windowMs := clampDurationMs(window, 1)
	ttlMs := clampDurationMs(ttl, windowMs*2)
	res, err := r.fwScript.Run(ctx, r.client, []string{r.baseKey(key)},
		limit, windowMs, n, ttlMs,
	).Result()
	if err != nil {
		return store.EvalResult{}, err
	}

	return parseEvalResult(res, now)
}

// AllowSlidingWindowCounter performs an atomic sliding window counter check in Redis using Lua script and Redis TIME.
func (r *Redis) AllowSlidingWindowCounter(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (store.EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return store.EvalResult{}, err
	}
	now := time.Now()
	windowMs := clampDurationMs(window, 1)
	ttlMs := clampDurationMs(ttl, windowMs*2)
	res, err := r.swcScript.Run(ctx, r.client, []string{r.baseKey(key)},
		limit, windowMs, n, ttlMs,
	).Result()
	if err != nil {
		return store.EvalResult{}, err
	}

	return parseEvalResult(res, now)
}

// AllowSlidingWindowLog performs an atomic sliding window log check in Redis using Lua script and Redis TIME.
func (r *Redis) AllowSlidingWindowLog(ctx context.Context, key string, limit int64, window time.Duration, n int64, ttl time.Duration) (store.EvalResult, error) {
	if err := ctx.Err(); err != nil {
		return store.EvalResult{}, err
	}
	now := time.Now()
	windowMs := clampDurationMs(window, 1)
	ttlMs := clampDurationMs(ttl, windowMs*2)
	res, err := r.swlScript.Run(ctx, r.client, []string{r.baseKey(key)},
		limit, windowMs, n, ttlMs,
	).Result()
	if err != nil {
		return store.EvalResult{}, err
	}

	return parseEvalResult(res, now)
}
