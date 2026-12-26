# 🚦 rateshield

A high-performance, distributed, zero-allocation rate limiting library for Go.

[![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat&logo=go)](https://go.dev/)
[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield.svg)](https://pkg.go.dev/github.com/bshome19/rateshield)
[![Go Report Card](https://goreportcard.com/badge/github.com/bshome19/rateshield)](https://goreportcard.com/report/github.com/bshome19/rateshield)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

---

## 🚀 Features

- ⚡ **Ultra-Fast & Zero-Allocation** — Sub-40ns execution time and `0 B/op` allocations for Token Bucket, Fixed Window, and Sliding Window Counter.
- 🪶 **Zero-Dependency Core Module** — The root module (`github.com/bshome19/rateshield`) uses Go stdlib only; Redis and framework middlewares ship as independent sub-modules.
- 🔒 **Sharded Mutex Memory Engine** — 64-shard `hash/maphash` (per-instance seeded) in-memory store with cache-line padding and bounded `MaxEntries` (`ceil(MaxEntries/64) * 64`, minimum 64 when `> 0`) $O(1)$ approximate eviction.
- 🔴 **Cluster-Safe Atomic Redis** — Single-RTT Lua scripts using `{hash_tag}` keys (zero `CROSSSLOT` errors) and authoritative Redis `TIME` (zero clock skew).
- 🛡️ **Multi-Tier Resilient Failover** — Circuit-breaker-backed fallback from Primary (e.g. Redis) to Secondary (e.g. In-Memory) with `FallbackScaleFactor` to prevent limit amplification and client-cancellation safety (`context.Canceled` never trips the breaker).
- 🎯 **Multiple Rate Limiting Algorithms** — Token Bucket, Sliding Window Counter, Fixed Window Counter, and Sliding Window Log, with weighted cost (`AllowN`) and dynamic per-key/per-tenant quotas (`PolicyResolver`).
- 🧮 **Several Limits per Request** — Combine limits such as 10 per second and 1,000 per day with `NewMulti`.
- 🔌 **First-Class HTTP Middleware** — Adapters for `net/http`, **Gin**, **Fiber**, **Echo**, and **Chi**.
- 📊 **Observability Hooks & Rate Limit Headers** — Optional `Hooks` callbacks (`OnAllow`, `OnDeny`, `OnError`) that receive the request context, `FallbackConfig` callbacks for failover, plus `X-RateLimit-*` headers and the `RateLimit-*` names from an early IETF draft.

---

## ⚡ Performance Benchmarks

Tested on **12th Gen Intel(R) Core(TM) i5-12450H** (`go test -run='^$' -bench=. -benchmem .`):

### Zero-Allocation High-Throughput Engine (`Allow` / `AllowN`)
| Benchmark | Execution Speed | Memory (B/op) | Allocations | Complexity |
| :--- | :---: | :---: | :---: | :---: |
| **Token Bucket (Multi-Key Sharded)** | **~36 ns/op** | **0 B/op** | **0 allocs/op** | $O(1)$ |
| **Token Bucket (Single-Key Contended)** | **~407 ns/op** | **0 B/op** | **0 allocs/op** | $O(1)$ |
| **Fixed Window (Single-Key)** | **~320 ns/op** | **0 B/op** | **0 allocs/op** | $O(1)$ |
| **Sliding Window Counter (Single-Key)** | **~360 ns/op** | **0 B/op** | **0 allocs/op** | $O(1)$ |
| **Sliding Window Log (Single-Key)** | **~1,986 ns/op** | **64 B/op** | **1 alloc/op** | $O(\log N)$ |

> **Note:** Intel table numbers vary by ±20% across runs depending on system load and thermal conditions. Multi-key sharded benchmarks show best-case throughput where requests distribute across independent lock domains. Do not compare numbers directly across different CPUs/architectures — run `benchstat` on identical hardware.

### Parallel Zipf-Skewed & Multi-Key Sample (Apple M5, `go test -run='^$' -bench=ZeroAlloc -benchmem .`)
| Benchmark | Execution Speed | Memory (B/op) | Allocations |
| :--- | :---: | :---: | :---: |
| **Token Bucket (Multi-Key Sharded)** | **~60.3 ns/op** | **0 B/op** | **0 allocs/op** |
| **Token Bucket (Zipf Hot/Cold Skew)** | **~100.5 ns/op** | **0 B/op** | **0 allocs/op** |
| **Sliding Window Counter (Zipf Hot/Cold Skew)** | **~97.7 ns/op** | **0 B/op** | **0 allocs/op** |

---

## 🏗️ Architecture

`rateshield` follows the **Strategy Pattern** combined with **Dependency Inversion**:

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

---

## 📦 Installation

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

---

## 🚦 Quick Start

### 1. Basic Usage (Unified Options API)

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

---

### 2. Distributed Redis Storage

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

---

### 3. Multi-Tier Resilient Storage Fallback

Automatically falls back to bounded local in-memory rate limiting if Redis fails, using a circuit breaker and optional `FallbackScaleFactor` (e.g., `1.0 / replicas`) to prevent per-node limit amplification:

```go
primaryRedis, _ := rstore.New(rstore.Config{Client: redisClient})
secondaryMem := store.NewMemoryWithConfig(store.MemoryConfig{
	MaxEntries: 100_000, // bounded memory to protect against key-cardinality DoS
})

resilientStore, err := store.NewFallback(store.FallbackConfig{
	Primary:             primaryRedis,
	Secondary:           secondaryMem,
	FallbackScaleFactor: 0.25, // e.g., 4 API replicas
	OnFallback: func(ctx context.Context, key string, err error) {
		slog.WarnContext(ctx, "rate limiter using fallback store", "error", err)
	},
})
if err != nil {
	log.Fatal(err)
}
defer resilientStore.Close() // also closes Primary and Secondary

limiter, _ := rateshield.New(
	rateshield.WithAlgorithm(rateshield.TokenBucketAlgorithm),
	rateshield.WithStore(resilientStore),
	// Every hook is optional and receives the request's context.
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

---

### 4. Dynamic Per-Key / Per-Tenant Quotas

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

---

### 5. Several Limiters on One Store

Limiters that share a store and see the same keys (for example, both keyed by IP) need distinct names. Without them, limiters using the same algorithm consume each other's quota:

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

### 6. Several Limits on One Request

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

---

## 🔌 Framework Support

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

The extractors in the next section take an `*http.Request`. With Gin, wrap them: `rgin.KeyFromRequest(rateshield.KeyByHeader("X-API-Key"))`.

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

### Custom Responses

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

---

## 🔑 Key Extractors & Security

> ⚠️ **Breaking Migration Warning (`KeyByIP` Default):** `KeyByIP` now reads **only** `r.RemoteAddr` and ignores `X-Forwarded-For` / `X-Real-IP` by default (Echo's default likewise uses `rateshield.KeyByIP(c.Request())`). If your service runs behind **Nginx, AWS ALB, Cloudflare, or Render** and uses `*Simple` defaults, **all users will collapse into the reverse-proxy IP bucket and hit 429s** until you explicitly configure `NewTrustedIPExtractor` or `KeyByTrustedHops`. In **Fiber**, `c.IP()` reads `RemoteAddr` unless `ProxyHeader` is set — if you enable `ProxyHeader`, also configure `EnableTrustedProxyCheck: true` and `TrustedProxies` in `fiber.Config` to avoid header spoofing.

| Key Extractor | Description | Recommended Use Case |
| :--- | :--- | :--- |
| `KeyByIP` | Reads **only** `RemoteAddr` (port stripped) and groups IPv6 by `/64`, the block one client normally controls | **Safe default** for direct internet exposure |
| `KeyByExactIP` | Like `KeyByIP`, but keeps exact IPv6 addresses | When each IPv6 address is a separate client |
| `NewTrustedIPExtractor(cfg)` | Trusts `X-Forwarded-For` / `X-Real-IP` **only** when `RemoteAddr` matches `TrustedProxies` / `TrustedProxyPrefixes`, walking right-to-left; groups IPv6 by `/64` (change with `IPv6PrefixBits`) | **Behind reverse proxy** (Nginx, ALB, Envoy, Cloudflare) |
| `KeyByTrustedHops(hops)` | Picks the IP `hops` positions from the right of `X-Forwarded-For`; groups IPv6 by `/64` | Managed edge proxies with dynamic IPs |
| `KeyByIPv6Prefix(48, base)` | Masks extracted IPv6 addresses to the given prefix (leaves IPv4 untouched) | Defending against clients that control more than a `/64` |
| `KeyByHeader(name)` | Rate limits by HTTP header value (e.g., `X-API-Key`) | API keys or tokens validated **before** the rate limiter |
| `KeyByUserID(header)` | Uses User ID header with fallback to `KeyByIP` | Authenticated user sessions |
| `KeyByEndpoint` | Rate limits by `METHOD:Path` (raw path; prefer router route templates for parameterized routes) | Endpoint-level global rate limits |

If an extractor returns an empty key, for example because the header is missing, the middleware limits by client IP instead. Use `Skip` to exempt requests.

> 🔒 **Security Tip — `FailOpen` vs. `FailClosed`:** `FailOpen` prioritizes general API availability when the storage backend is unreachable. For **auth, login, OTP, password reset, and payment endpoints**, explicitly configure `FailClosed` on the middleware config to prevent brute-force bypasses during outages. Blocked requests get a `503`.

---

## 📊 Algorithm Comparison

| Algorithm | Recommended Use Case | Pros | Cons |
| :--- | :--- | :--- | :--- |
| **Token Bucket** | API Rate Limiting, Bursty Traffic | Handles sudden bursts smoothly; high precision. | Requires tracking rate & capacity. |
| **Sliding Window Counter** | High-Scale Distributed Web Services | $O(1)$ memory; smooth boundary transition; Cloudflare standard. | Approximate estimation near boundary (~99.9% accuracy). |
| **Fixed Window** | Simple APIs, Fixed Quotas (e.g. 1000/day) | Extremely simple, low overhead. | Traffic spike at window boundaries. |
| **Sliding Window Log** | Audit Compliance, Strict Zero-Burst APIs | 100% exact request log tracking. | $O(N)$ memory growth under heavy QPS. |

---

## ⚙️ Options Reference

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

---

## 📄 License

Distributed under the MIT License. See `LICENSE` for more information.
