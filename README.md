# rateshield

Rate limiting for Go services that keeps working when Redis goes down.

[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield.svg)](https://pkg.go.dev/github.com/bshome19/rateshield)
[![CI](https://github.com/bshome19/rateshield/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/bshome19/rateshield/actions/workflows/ci.yml?query=branch%3Amain)
[![Coverage](https://codecov.io/gh/bshome19/rateshield/branch/main/graph/badge.svg)](https://codecov.io/gh/bshome19/rateshield)
[![Go Report Card](https://goreportcard.com/badge/github.com/bshome19/rateshield)](https://goreportcard.com/report/github.com/bshome19/rateshield)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

`rateshield` is for Go APIs that run on several servers and share their limits through Redis. If Redis fails, each server keeps limiting from memory, with its share of the limit, until Redis is back. It also works on a single server without Redis.

- **Redis failover:** a circuit breaker switches to in-memory limits and back again. [How it works](#when-redis-goes-down)
- **Middleware** for `net/http`, Gin, Fiber, Echo and Chi, with rate limit headers and safe client IP handling behind proxies.
- **Four algorithms:** token bucket, fixed window, sliding window counter and sliding window log.
- **Flexible limits:** [different limits per customer](#different-limits-per-customer), [several limits on one request](#several-limits-on-one-request), and requests that cost more than one.
- **Redis Cluster support:** each check is one atomic script that uses the Redis clock, so servers with different clocks agree.
- **No dependencies in the core module.** Redis and each framework are separate modules.

The API may still change before v1.0.0. The [changelog](CHANGELOG.md) lists every breaking change.

## Quick start

```bash
go get github.com/bshome19/rateshield
```

```go
package main

import (
	"log"
	"net/http"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
)

func main() {
	// Each client IP gets 5 requests per second, with bursts of up to 10.
	limiter, err := rateshield.New(
		rateshield.WithRate(5),
		rateshield.WithCapacity(10),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer limiter.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello\n"))
	})

	log.Fatal(http.ListenAndServe(":8080", middleware.StdlibSimple(limiter)(mux)))
}
```

Send 15 requests at once, and the ones over the limit get a `429`:

```bash
seq 15 | xargs -P 15 -I{} curl -s -o /dev/null -w "%{http_code}\n" http://localhost:8080/
```

Behind a load balancer or proxy, every request seems to come from the proxy's IP. Read [Running behind a proxy](#running-behind-a-proxy) before you deploy.

## Installation

Install only the zero-dependency core module:

```bash
go get github.com/bshome19/rateshield
```

Install optional sub-modules as needed:

```bash
go get github.com/bshome19/rateshield/store/redis
go get github.com/bshome19/rateshield/middleware/gin
go get github.com/bshome19/rateshield/middleware/fiber
go get github.com/bshome19/rateshield/middleware/echo
go get github.com/bshome19/rateshield/middleware/chi
```

**Requirements:**

| Module | Minimum Go Version | Reason |
| :--- | :---: | :--- |
| `github.com/bshome19/rateshield` | **Go 1.24+** | Zero external dependencies (stdlib only) |
| `github.com/bshome19/rateshield/middleware/chi` | **Go 1.24+** | `chi/v5` requires Go 1.24 |
| `github.com/bshome19/rateshield/middleware/echo` | **Go 1.26+** | `echo/v4` requires Go 1.26 |
| `github.com/bshome19/rateshield/middleware/fiber` | **Go 1.26+** | Patched `golang.org/x/sys` / `x/tools` require Go 1.26 |
| `github.com/bshome19/rateshield/middleware/gin` | **Go 1.26+** | Patched `golang.org/x/*` / `quic-go` require Go 1.26 |
| `github.com/bshome19/rateshield/store/redis` | **Go 1.26+** | `go-redis/v9` requires Go 1.26 |

## Usage

### Without HTTP

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/bshome19/rateshield"
)

func main() {
	// Create a limiter using Token Bucket algorithm (10 req/sec, capacity of 20)
	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.TokenBucketAlgorithm),
		rateshield.WithRate(10),
		rateshield.WithCapacity(20),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer limiter.Close()

	ctx := context.Background()
	res, err := limiter.Allow(ctx, "user:123")
	if err != nil {
		log.Fatal(err)
	}

	if res.Allowed {
		fmt.Printf("✅ Request allowed! Remaining: %d/%d\n", res.Remaining, res.Limit)
	} else {
		fmt.Printf("❌ Exceeded! Retry after: %v\n", res.RetryAfter)
	}
}
```

`AllowN(ctx, key, n)` charges `n` requests at once, for example for a batch or an expensive call.

### Sharing limits through Redis

```go
package main

import (
	"log"
	"time"

	"github.com/bshome19/rateshield"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

func main() {
	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})

	redisStore, err := rstore.New(rstore.Config{
		Client: rdb, // accepts *redis.Client, *redis.ClusterClient, or *redis.Ring
		Prefix: "api:rateshield:",
	})
	if err != nil {
		log.Fatal(err)
	}
	defer redisStore.Close() // you close the stores you create; limiter.Close leaves them open

	// Sliding Window Counter limiter backed by Redis Cluster-safe Lua scripts
	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
		rateshield.WithLimit(100),
		rateshield.WithWindow(time.Minute),
		rateshield.WithStore(redisStore),
	)
	if err != nil {
		log.Fatal(err)
	}
	_ = limiter // use it directly or in middleware
}
```

### When Redis goes down

`NewFallback` wraps the Redis store and switches to an in-memory store when Redis fails:

```go
redisStore, err := rstore.New(rstore.Config{Client: rdb})
if err != nil {
	log.Fatal(err)
}

resilient, err := store.NewFallback(store.FallbackConfig{
	Primary: redisStore,
	Secondary: store.NewMemoryWithConfig(store.MemoryConfig{
		MaxEntries: 100_000, // bounds memory use; set it well above your number of clients
	}),
	FallbackScaleFactor: 0.25, // 4 servers, so each allows a quarter of the limit
	OnFallback: func(ctx context.Context, key string, err error) {
		slog.WarnContext(ctx, "rate limiting from memory", "error", err)
	},
})
if err != nil {
	log.Fatal(err)
}
defer resilient.Close() // also closes both stores

limiter, err := rateshield.New(
	rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
	rateshield.WithLimit(100),
	rateshield.WithWindow(time.Minute),
	rateshield.WithStore(resilient),
)
```

1. A request that fails on Redis is checked in memory instead.
2. After 5 failures in a row, requests skip Redis, so they no longer wait for it to time out.
3. After 5 seconds, one request at a time tries Redis again. Two successes in a row switch back to it.

Change these numbers with `FailureThreshold`, `Cooldown` and `SuccessThreshold`.

If only some calls fail, for example because one Redis Cluster node is down, there may never be 5 failures in a row. Set `FailureRate: 0.2` to also skip Redis when at least 20% of calls fail. Choose a rate below the share of keys that one node holds: 0.2 suits three nodes, and 0.1 suits six. In our test with one of three nodes frozen and timeouts of 100 ms, 600 requests in a row took 46 seconds without `FailureRate` and 1.1 seconds with it.

`FailureRate` needs at least 20 calls within 10 seconds. It's off by default, because while Redis is skipped, all requests are counted in memory, including those Redis could have served.

To see a failover happen, [run the demo](examples/distributed/README.md) with Docker.

- **Set `FallbackScaleFactor` to `1.0 / servers`.** Without it, each server allows the full limit, so 4 servers together allow 4 times as much. A scaled limit never goes below 1.
- **Counts don't carry over.** The in-memory store starts empty, so a client can get some extra requests at the switch.
- **Give the Redis client short timeouts and no retries.** Until the breaker opens, each failing request waits for them: 5 seconds with go-redis defaults if Redis hangs. See [the settings we suggest](store/redis/README.md#make-the-client-fail-fast).
- **Client disconnects don't count as failures.** A canceled request context never trips the breaker. If the client is gone before its limit is checked, your handler doesn't run.

### Block some endpoints while Redis is down

Counting from memory is right for most endpoints. For login, one-time codes, password resets and payments, you may prefer to block requests, so an outage can't be used to get around the limit. Give those limiters `resilient.PrimaryOnly()` and `FailClosed`:

```go
loginLimiter, err := rateshield.New(
	rateshield.WithName("login"), // limiters that share a store need distinct names
	rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
	rateshield.WithLimit(5),
	rateshield.WithWindow(time.Minute),
	rateshield.WithStore(resilient.PrimaryOnly()), // never counts in memory
)
if err != nil {
	log.Fatal(err)
}

login := middleware.Stdlib(middleware.Config{
	Limiter:      loginLimiter,
	FailStrategy: rateshield.FailClosed, // 503 while Redis is down
})(loginHandler)
```

Both limiters share one circuit breaker, so once it opens, logins get their `503` at once instead of waiting for Redis to time out.

`FailClosed` does nothing on a limiter that uses `resilient` directly: memory takes over, so nothing fails.

Without `NewFallback`, `FailStrategy` alone decides what happens when the store fails. `FailOpen`, the default, lets requests through, and `FailClosed` blocks them.

### Different limits per customer

```go
limiter, _ := rateshield.New(
	rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
	rateshield.WithLimit(100), // default (free tier)
	rateshield.WithWindow(time.Minute),
	rateshield.WithPolicyResolver(func(ctx context.Context, key string) (rateshield.Policy, bool) {
		if strings.HasPrefix(key, "pro:") {
			return rateshield.Policy{Limit: 5000, Window: time.Minute}, true
		}
		return rateshield.Policy{}, false
	}),
)
```

If the resolver returns an unusable policy, such as `Limit: 0`, the limiter's own limits apply and `Hooks.OnError` receives `ErrInvalidConfig`. To block a tenant entirely, reject its requests before the limiter.

### Several limiters on one store

Limiters that share a store and see the same keys (for example, both keyed by IP) need distinct names. Without them, limiters using the same algorithm consume each other's quota. Name all of them: a limiter without a name uses keys as they are, so if clients can choose its keys, one could send `login:203.0.113.8` and use up that client's quota in the limiter named `login`.

```go
api, _ := rateshield.New(
	rateshield.WithName("api"),
	rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
	rateshield.WithLimit(1000),
	rateshield.WithWindow(time.Hour),
	rateshield.WithStore(sharedStore),
)
login, _ := rateshield.New(
	rateshield.WithName("login"),
	rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
	rateshield.WithLimit(5),
	rateshield.WithWindow(time.Hour),
	rateshield.WithStore(sharedStore),
)
```

### Several limits on one request

`NewMulti` combines limiters into one that allows a request only if all of them do. The result works with every middleware:

```go
perSecond, err := rateshield.New(
	rateshield.WithName("second"),
	rateshield.WithRate(10),
	rateshield.WithCapacity(10),
	rateshield.WithStore(sharedStore),
)
if err != nil {
	log.Fatal(err)
}
perDay, err := rateshield.New(
	rateshield.WithName("day"),
	rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
	rateshield.WithLimit(1000),
	rateshield.WithWindow(24*time.Hour),
	rateshield.WithStore(sharedStore),
)
if err != nil {
	log.Fatal(err)
}
limiter, err := rateshield.NewMulti(perSecond, perDay)
```

- **Put the shortest window first.** Limits are checked in order until one denies the request, and the ones before it have already counted it. With the daily limit first, requests over the per-second limit would use up the daily quota.
- **Headers show one limit:** the one that denied the request, or otherwise the one with the fewest requests remaining.
- **Redis:** each limit is a separate round trip.
- **Store failures:** checking stops at the first limit whose store fails, and the middleware's `FailStrategy` decides what happens.

### Logging and metrics

Every hook is optional and receives the request's context:

```go
limiter, err := rateshield.New(
	rateshield.WithHooks(rateshield.Hooks{
		OnDeny: func(ctx context.Context, key string, res rateshield.Result) {
			slog.InfoContext(ctx, "rate limited", "retry_after", res.RetryAfter)
		},
		OnError: func(ctx context.Context, key string, err error) {
			slog.ErrorContext(ctx, "rate limiter error", "error", err)
		},
	}),
)
```

`OnAllow` runs for each allowed request.

## Framework support

### Standard `net/http`
```go
import (
	"net/http"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
)

limiter, _ := rateshield.New(
	rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
	rateshield.WithLimit(100),
	rateshield.WithWindow(time.Minute),
)

handler := middleware.StdlibSimple(limiter)(mux)
http.ListenAndServe(":8080", handler)
```

### Gin
```go
import rgin "github.com/bshome19/rateshield/middleware/gin"

r := gin.Default()
r.Use(rgin.NewSimple(limiter))

// Or limit by route parameter
r.GET("/tenants/:id", rgin.New(rgin.Config{
	Limiter:      limiter,
	KeyExtractor: func(c *gin.Context) string { return "tenant:" + c.Param("id") },
}), handler)
```

The [key extractors](#choosing-what-to-limit-by) take an `*http.Request`. With Gin, wrap them: `rgin.KeyFromRequest(rateshield.KeyByHeader("X-API-Key"))`.

### Fiber
```go
import rfiber "github.com/bshome19/rateshield/middleware/fiber"

app := fiber.New()
app.Use(rfiber.NewSimple(limiter))
```

### Echo
```go
import recho "github.com/bshome19/rateshield/middleware/echo"

e := echo.New()
e.Use(recho.NewSimple(limiter))
```

### Chi
```go
import rchi "github.com/bshome19/rateshield/middleware/chi"

r := chi.NewRouter()
r.Use(rchi.NewSimple(limiter))
```

### Custom responses

Every middleware config accepts the same handlers, using the framework's own context type:

```go
login := middleware.Stdlib(middleware.Config{
	Limiter:      limiter,
	FailStrategy: rateshield.FailClosed,
	// Over the limit. The rate limit and Retry-After headers are already set. Default: JSON 429.
	DeniedHandler: func(w http.ResponseWriter, r *http.Request, result rateshield.Result) {
		http.Error(w, "too many login attempts", http.StatusTooManyRequests)
	},
	// The store failed and FailClosed blocked the request. Default: 503.
	StoreErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		http.Error(w, "please try again shortly", http.StatusServiceUnavailable)
	},
})
```

`StoreErrorHandler` requires `FailClosed`: with `FailOpen` it would never run, so creating the middleware panics.

### Response headers

| Header | Value |
| :--- | :--- |
| `X-RateLimit-Limit`, `RateLimit-Limit` | The limit |
| `X-RateLimit-Remaining`, `RateLimit-Remaining` | Requests left |
| `X-RateLimit-Reset` | When the limit resets, as a Unix timestamp |
| `RateLimit-Reset` | Seconds until the limit resets |
| `Retry-After` | Seconds to wait; only on denied requests |

The `RateLimit-*` names come from an early IETF draft.

## Running behind a proxy

By default, the middleware limits by the address that opened the connection and ignores `X-Forwarded-For`, because any client can send that header. Behind Nginx, a load balancer, Cloudflare or a platform such as Render, that address is the proxy's, so **all your users would share one limit**. Tell `rateshield` which proxies to trust:

```go
clientIP, err := rateshield.NewTrustedIPExtractor(rateshield.TrustedIPConfig{
	TrustedProxies: []string{"10.0.0.0/8"}, // your proxies' addresses
})
if err != nil {
	log.Fatal(err)
}

handler := middleware.Stdlib(middleware.Config{
	Limiter:      limiter,
	KeyExtractor: clientIP,
})(mux)
```

For logged-in users, pass the same extractor to `KeyByUserIDOr`, so that requests without a user ID are limited by the client's address and not the proxy's:

```go
KeyExtractor: rateshield.KeyByUserIDOr("X-User-ID", clientIP),
```

If the proxies' addresses change, use `rateshield.KeyByTrustedHops(1)`, where `1` is the number of proxies in front of your app. Only use it if clients can't reach the app without going through them.

- **Chi:** the same `KeyExtractor` works in `rchi.Config`.
- **Gin:** `KeyExtractor: rgin.KeyFromRequest(clientIP)`
- **Echo:** `KeyExtractor: func(c echo.Context) string { return clientIP(c.Request()) }`
- **Fiber** uses `c.IP()`, so configure Fiber itself: set `ProxyHeader`, `EnableTrustedProxyCheck: true` and `TrustedProxies` in `fiber.Config`. For `ProxyHeader`, choose a header your proxy always overwrites, such as `X-Real-IP` set by Nginx or `CF-Connecting-IP` from Cloudflare. Avoid `X-Forwarded-For`: most proxies append to it, and Fiber reads the part a client can fake.

### Choosing what to limit by

| Key Extractor | Description | Recommended Use Case |
| :--- | :--- | :--- |
| `KeyByIP` | Reads **only** `RemoteAddr` (port stripped) and groups IPv6 by `/64`, the block one client normally controls | **Safe default** for direct internet exposure |
| `KeyByExactIP` | Like `KeyByIP`, but keeps exact IPv6 addresses | When each IPv6 address is a separate client |
| `NewTrustedIPExtractor(cfg)` | Trusts `X-Forwarded-For` / `X-Real-IP` **only** when `RemoteAddr` matches `TrustedProxies` / `TrustedProxyPrefixes`, walking right-to-left; groups IPv6 by `/64` (change with `IPv6PrefixBits`) | **Behind reverse proxy** (Nginx, ALB, Envoy, Cloudflare) |
| `KeyByTrustedHops(hops)` | Picks the IP `hops` positions from the right of `X-Forwarded-For`; groups IPv6 by `/64` | Managed edge proxies with dynamic IPs |
| `KeyByIPv6Prefix(48, base)` | Masks extracted IPv6 addresses to the given prefix (leaves IPv4 untouched) | Defending against clients that control more than a `/64` |
| `KeyByHeader(name)` | Rate limits by HTTP header value (e.g., `X-API-Key`), with the key `header:<value>` | API keys or tokens validated **before** the rate limiter |
| `KeyByUserID(header)` | Uses User ID header, with the key `user:<id>` and fallback to `KeyByIP` | Authenticated user sessions, without a proxy |
| `KeyByUserIDOr(header, fallback)` | Like `KeyByUserID`, with your own fallback | Authenticated user sessions [behind a proxy](#running-behind-a-proxy) |
| `KeyByEndpoint` | Rate limits by `METHOD:Path` (raw path; prefer router route templates for parameterized routes). `HEAD` counts as `GET`, and non-standard methods share one limit | Endpoint-level global rate limits |

If an extractor returns an empty key, for example because the header is missing, the middleware limits by client IP instead. Use `Skip` to exempt requests.

If you write your own extractor for a value that clients choose, add a prefix, such as `"tenant:" + id`. Otherwise a client could send another client's IP address and use up its limit.

Keys longer than 256 bytes are stored as a SHA-256 hash, so clients can't fill the store with huge paths or headers. Hooks and policy resolvers still get the original key.

## Algorithms

| Algorithm | Recommended Use Case | Pros | Cons |
| :--- | :--- | :--- | :--- |
| **Token Bucket** | API Rate Limiting, Bursty Traffic | Handles sudden bursts smoothly; high precision. | Requires tracking rate & capacity. |
| **Sliding Window Counter** | High-Scale Distributed Web Services | $O(1)$ memory; no burst at window boundaries. | Approximate: assumes the previous window's requests were evenly spread. |
| **Fixed Window** | Simple APIs, Fixed Quotas (e.g. 1000/day) | Extremely simple, low overhead. | Traffic spike at window boundaries. |
| **Sliding Window Log** | Audit Compliance, Strict Zero-Burst APIs | 100% exact request log tracking. | $O(N)$ memory growth under heavy QPS. |

See [Algorithms](docs/algorithms.md) for how each one works.

## Options

`New` returns `ErrInvalidConfig` if you pass an option the selected algorithm does not use.

| Option | Description | Default |
| :--- | :--- | :--- |
| `WithAlgorithm(alg)` | Sets rate limiting algorithm | `TokenBucketAlgorithm` |
| `WithName(name)` | Namespaces keys so limiters can share a store | none |
| `WithRate(rate)` | Token refill rate per second (token bucket only) | `10` |
| `WithCapacity(cap)` | Maximum burst capacity (token bucket only) | `20` |
| `WithLimit(limit)` | Maximum requests per window (window algorithms only) | `100` |
| `WithWindow(win)` | Window duration (window algorithms only) | `1 * time.Minute` |
| `WithStore(store)` | Storage backend | `store.NewMemory()` |
| `WithTTL(ttl)` | State retention duration (raised automatically to cover a full token bucket refill) | `1 * time.Hour` |
| `WithHooks(hooks)` | Lifecycle observability callbacks | `nil` |
| `WithPolicyResolver(fn)` | Dynamic per-key / per-tenant quota resolver | `nil` |

`FailStrategy` and `KeyExtractor` are set on the HTTP middleware config, not on the limiter.

## Which library should I use?

`rateshield` fits best when several servers share limits through Redis and must keep limiting if it fails. It is also new, so the established libraries below have seen far more production use.

| If you want | Consider |
| :--- | :--- |
| One limit inside one process, or to wait for a slot instead of rejecting | [`golang.org/x/time/rate`](https://pkg.go.dev/golang.org/x/time/rate) |
| A small `net/http` or Chi limiter, with an optional Redis backend that falls back to memory | [`go-chi/httprate`](https://github.com/go-chi/httprate) |
| A small GCRA limiter for Redis, without middleware | [`go-redis/redis_rate`](https://github.com/go-redis/redis_rate) |
| A long-established limiter for `net/http`, Gin or FastHTTP | [`ulule/limiter`](https://github.com/ulule/limiter) |
| A leaky bucket or built-in Prometheus metrics | [`AliRizaAynaci/gorl`](https://github.com/AliRizaAynaci/gorl) |
| Redis limits with a circuit breaker and per-server limits during an outage, on `net/http`, Gin, Fiber, Echo or Chi | `rateshield` |

Based on each project's documentation in December 2026. Corrections are welcome.

## Performance

In-memory store, called from 10 goroutines at once on an Apple M5 with Go 1.27. Each figure is the median of six runs:

| Algorithm | 64 keys | One key |
| :--- | ---: | ---: |
| Token bucket | 62 ns | 199 ns |
| Fixed window | 60 ns | 181 ns |
| Sliding window counter | 61 ns | 184 ns |
| Sliding window log | not measured | 850 ns |

None of these runs allocated memory per request. The sliding window log stores a timestamp for every allowed request, so its memory grows with the limit.

One key is slower because every goroutine waits for the same lock. With Redis, the network round trip matters far more than any of these numbers. To measure on your own machine:

```bash
go test -run='^$' -bench=. -benchmem -count=6 .
```

## How it works

```
 ┌──────────────────────────────────────────────────────────────────┐
 │                        HTTP Request / API                        │
 └────────────────────────────────┬─────────────────────────────────┘
                                  │
                                  ▼
 ┌──────────────────────────────────────────────────────────────────┐
 │                   Middleware / Key Extractor                     │
 │          (net/http, Gin, Fiber, Echo, Chi | IP / User)           │
 └────────────────────────────────┬─────────────────────────────────┘
                                  │
                                  ▼
 ┌──────────────────────────────────────────────────────────────────┐
 │                        rateshield.Limiter                        │
 └────────────────────────────────┬─────────────────────────────────┘
                                  │
         ┌────────────────────────┼────────────────────────┐
         ▼                        ▼                        ▼
 ┌───────────────┐        ┌───────────────┐        ┌───────────────┐
 │ Token Bucket  │        │ Fixed Window  │        │Sliding Window │
 └───────┬───────┘        └───────┬───────┘        └───────┬───────┘
         │                        │                        │
         └────────────────────────┼────────────────────────┘
                                  │
                                  ▼
 ┌──────────────────────────────────────────────────────────────────┐
 │                         store.Store                              │
 │   (Sharded Memory | Atomic Redis Lua | Resilient Fallback)       │
 └──────────────────────────────────────────────────────────────────┘
```

## Contributing

Bug reports and pull requests are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems privately, as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
