# Getting Started with rateshield

This guide will help you integrate rateshield into your Go application.

## Installation

Install the zero-dependency core module:

```bash
go get github.com/bshome19/rateshield
```

Install optional sub-modules only if you need them:

```bash
go get github.com/bshome19/rateshield/store/redis
go get github.com/bshome19/rateshield/middleware/gin
go get github.com/bshome19/rateshield/middleware/fiber
go get github.com/bshome19/rateshield/middleware/echo
go get github.com/bshome19/rateshield/middleware/chi
```

## Basic Usage

### 1. Create a Store

First, create a storage backend:

```go
import (
    "github.com/bshome19/rateshield/store"
    rstore "github.com/bshome19/rateshield/store/redis"
)

// In-memory store (bounded to prevent cardinality DoS)
memStore := store.NewMemoryWithConfig(store.MemoryConfig{
    MaxEntries: 100_000,
})
defer memStore.Close()

// Redis store (distributed, Cluster-safe hash tags, authoritative Redis TIME)
redisStore, err := rstore.New(rstore.Config{
    Client: redisClient,
    Prefix: "ratelimit:",
})
defer redisStore.Close()
```

You close the stores you create. A limiter's `Close` only closes the in-memory store that `rateshield.New` creates when you do not pass one.

### 2. Create a Limiter

Choose an algorithm and create a limiter:

```go
import (
    "time"

    "github.com/bshome19/rateshield/algorithms"
)

// Token Bucket: 10 req/sec, burst of 20
limiter, err := algorithms.NewTokenBucket(algorithms.TokenBucketConfig{
    Rate:     10,
    Capacity: 20,
    Store:    memStore,
})

// Sliding Window Counter: 100 requests per minute
limiter, err := algorithms.NewSlidingWindowCounter(algorithms.SlidingWindowCounterConfig{
    Limit:  100,
    Window: time.Minute,
    Store:  memStore,
})

// Fixed Window: 1000 requests per hour
limiter, err := algorithms.NewFixedWindow(algorithms.FixedWindowConfig{
    Limit:  1000,
    Window: time.Hour,
    Store:  memStore,
})
```

### 3. Check Rate Limits

```go
result, err := limiter.Allow(ctx, "user:123")
if err != nil {
    // Handle error
}

if result.Allowed {
    // Process request
} else {
    // Reject request, retry after result.RetryAfter
}
```

### 4. Use Middleware

```go
import (
    "github.com/bshome19/rateshield"
    "github.com/bshome19/rateshield/middleware"
    rchi "github.com/bshome19/rateshield/middleware/chi"
    recho "github.com/bshome19/rateshield/middleware/echo"
    rfiber "github.com/bshome19/rateshield/middleware/fiber"
    rgin "github.com/bshome19/rateshield/middleware/gin"
)

// For net/http (behind a trusted proxy, configure NewTrustedIPExtractor;
// use rateshield.FailClosed for auth/login/OTP/payment routes)
extractor, _ := rateshield.NewTrustedIPExtractor(rateshield.TrustedIPConfig{
    TrustedProxies: []string{"10.0.0.0/8"},
    IPv6PrefixBits: 64,
})
handler := middleware.Stdlib(middleware.Config{
    Limiter:      limiter,
    KeyExtractor: extractor,
    FailStrategy: rateshield.FailOpen,
})(yourHandler)

// For Gin
router.Use(rgin.GinSimple(limiter))

// For Fiber
app.Use(rfiber.FiberSimple(limiter))

// For Echo
e.Use(recho.EchoSimple(limiter))

// For Chi
r.Use(rchi.ChiSimple(limiter))
```

## Next Steps

- Read [Algorithms Explained](algorithms.md) to understand the different algorithms
- Check out the [examples](../examples/) for complete working code
