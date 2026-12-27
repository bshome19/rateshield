# Rate Limiting Algorithms

`rateshield` provides four high-performance rate limiting algorithms, each optimized for different traffic characteristics and precision requirements.

---

## 1. Token Bucket

**Best for:** APIs with bursty traffic patterns, public endpoints.

### How it works:
- Tokens are continuously added to a bucket at a fixed rate per second.
- Each request consumes $N$ tokens (typically 1).
- Requests are permitted if sufficient tokens are available in the bucket.
- The bucket has a maximum capacity limit (burst size).

### Configuration:
```go
limiter, err := rateshield.New(
    rateshield.WithAlgorithm(rateshield.TokenBucketAlgorithm),
    rateshield.WithRate(10),     // 10 tokens added per second
    rateshield.WithCapacity(20), // Burst capacity of 20 tokens
)
```

### Characteristics:
- **Burst Handling:** Excellent (controlled bursts up to capacity).
- **Smoothness:** High.
- **Memory:** $O(1)$.
- **Performance:** Fast; see the [measurements](../README.md#performance).

---

## 2. Sliding Window Counter

**Best for:** High-traffic services on several servers.

### How it works:
- Divides time into sliding windows and tracks request counts across the current and previous window boundaries.
- Uses a weighted estimation formula:
  $$\text{Count} = \text{Count}_{\text{prev}} \times \left(1 - \frac{t - t_{\text{start}}}{\text{window}}\right) + \text{Count}_{\text{curr}}$$
- Provides smooth transitions across window boundaries without storing timestamps.

### Configuration:
```go
limiter, err := rateshield.New(
    rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
    rateshield.WithLimit(100),
    rateshield.WithWindow(time.Minute),
)
```

### Characteristics:
- **Burst Handling:** Smooth boundary decay.
- **Accuracy:** Approximate. It assumes the previous window's requests were evenly spread, so it can allow or deny slightly early when they were bunched together.
- **Memory:** $O(1)$ constant memory.
- **Performance:** Similar to token bucket.

---

## 3. Fixed Window Counter

**Best for:** Periodic quotas (e.g. 10,000 requests/day, tier-based billing quotas).

### How it works:
- Divides time into discrete, fixed windows (e.g., top of the hour or minute).
- Maintains a simple integer counter per window.
- Counter resets immediately when the window timestamp rolls over.

### Configuration:
```go
limiter, err := rateshield.New(
    rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
    rateshield.WithLimit(1000),
    rateshield.WithWindow(time.Hour),
)
```

### Characteristics:
- **Burst Handling:** Subject to boundary spikes (up to $2\times$ limit at window edges).
- **Accuracy:** Exact per fixed window.
- **Memory:** $O(1)$ lowest memory footprint.
- **Performance:** Fastest.

---

## 4. Sliding Window Log

**Best for:** Strict compliance auditing, financial transactions, zero-burst tolerance.

### How it works:
- Appends exact timestamp logs of every admitted request.
- On each evaluation, evicts timestamps outside the window range and computes the exact count.

### Configuration:
```go
limiter, err := rateshield.New(
    rateshield.WithAlgorithm(rateshield.SlidingWindowLogAlgorithm),
    rateshield.WithLimit(100),
    rateshield.WithWindow(time.Minute),
)
```

### Characteristics:
- **Burst Handling:** Zero burst allowed beyond strict limit.
- **Accuracy:** 100% mathematically exact.
- **Memory:** $O(N)$ where $N$ is the number of active requests in the window.
- **Performance:** Higher CPU overhead under very high QPS.

---

## Summary Comparison Matrix

| Algorithm | Burst Handling | Accuracy | Memory Complexity | CPU Complexity | Recommended Use Case |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **Token Bucket** | Controlled burst | High | $O(1)$ | $O(1)$ | Public REST APIs, Bursty Traffic |
| **Sliding Window Counter** | Smooth decay | Approximate | $O(1)$ | $O(1)$ | Microservices, High-QPS Endpoints |
| **Fixed Window** | Spike at boundary | Exact per window | $O(1)$ | $O(1)$ | Tier Quotas (Daily/Monthly) |
| **Sliding Window Log** | Zero burst | 100% exact | $O(N)$ | $O(\log N)$ | Auditing, High-Security Endpoints |

---

## Implementation Notes

- **Sub-millisecond durations:** Window durations below `1ms` are clamped to `1ms` in both in-memory and Redis stores to avoid divide-by-zero errors.
- **Sliding Window Log complexity:** Expired timestamp cutoff uses binary search (`sort.Search`) in $O(\log N)$ time, followed by slice compaction and `clear()` of evicted tails to release `*time.Location` pointers; appending `n` timestamps scales as $O(n)$ under the shard lock.
- **Bounded memory rounding:** `store.MemoryConfig.MaxEntries` divides across 64 shards with a minimum of 1 entry per shard (`ceil(MaxEntries / 64) * 64`, so values in `1..63` enforce an effective cap of `64`).
- **Choosing `MaxEntries`:** when the store is full, new keys replace old ones, and a client whose key is replaced starts again with its full limit, even if it was blocked. Set `MaxEntries` well above the number of clients you expect within the TTL (1 hour by default with `New`) or the window, whichever is longer. In our test with 100,000 IPv4 keys, each with one request, a key took about 180 bytes, or 560 for the Sliding Window Log, which grows with every request it allows. If an attacker may have very many addresses, use Redis for the limits that matter most.
- **Distributed time:** The `github.com/bshome19/rateshield/store/redis` sub-module derives timestamps from Redis `TIME` (in Unix milliseconds, safely within Lua 5.1 IEEE-754 double precision) and wraps keys in `{hash_tag}` for Redis Cluster safety.
- **Weighted cost & dynamic quotas:** All algorithms support `AllowN(ctx, key, n)` and dynamic per-key overrides via `PolicyResolver`. Avoid changing `Window` mid-flight for the same key on Fixed Window or Sliding Window Counter, as bucket numbering (`windowNum`) shifts.