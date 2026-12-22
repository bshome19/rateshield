# Changelog

All notable changes to `rateshield` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

> ⚠️ **Breaking Migration Warning (`KeyByIP`):** Upgrading behind Nginx, ALB, Cloudflare, or Render with `*Simple` middleware defaults will collapse all clients into the reverse-proxy IP bucket and trigger 429s until you switch to `rateshield.NewTrustedIPExtractor` or `rateshield.KeyByTrustedHops`. For Fiber, setting `ProxyHeader` without `EnableTrustedProxyCheck: true` and `TrustedProxies` leaves forwarding headers spoofable.

### Added
- Independent Go sub-modules for `store/redis`, `middleware/gin`, `middleware/fiber`, `middleware/echo`, `middleware/chi`, `e2e`, and `examples`. The root module `github.com/bshome19/rateshield` now has zero external dependencies.
- Observability `Hooks` interface and `HookFuncs` adapter (`OnAllow`, `OnDeny`, `OnError`, `OnFallback`) wired across all limiters and `store.FallbackStore`.
- Dynamic per-key / per-tenant quotas via `Policy` and `PolicyResolver` (`WithPolicyResolver`).
- `FallbackScaleFactor` and `IgnoreError` options on `store.FallbackConfig` (plus `store.ErrCircuitOpen`) to prevent limit amplification during failover and stop client cancellations (`context.Canceled`) from tripping the circuit breaker.
- `circuit.Breaker.ReleaseProbe()` to release half-open probe slots when a probe is aborted for non-backend reasons.
- `TrustedProxyPrefixes` and `IPv6PrefixBits` options on `TrustedIPConfig`, plus `MaskIPv6` and `KeyByIPv6Prefix` helpers.
- `goredis.UniversalClient` support in `store/redis` (supports `*redis.Client`, `*redis.ClusterClient`, and `*redis.Ring`).
- Go native fuzz tests (`FuzzKeyExtractor`, `FuzzMemoryStore`), shard cache-line size verification, `int64` overflow regression tests, and Zipf-skewed parallel benchmarks.

- `middleware.AllowRequest`, `middleware.SetRateLimitHeadersValue`, and `middleware.FormatDeniedRetryAfterSeconds` so `net/http`, Chi, Gin, Echo, and Fiber use `FastLimiter.AllowFast` and clamp `Retry-After` on 429 responses to at least `1s`.
- Multi-header `X-Forwarded-For` joining (`r.Header.Values`) in `NewTrustedIPExtractor` to resist multi-header smuggling.
- `store.EvalResult.Limit` so `FallbackStore` reports scaled failover limits in `X-RateLimit-Limit` / `RateLimit-Limit` headers.
- Panic-safe half-open probe release in `FallbackStore.allowPrimary` and `*redis.Ring` (`ForEachShard`) + per-master batched `DEL` in `store/redis` `Reset`.
- Monotonic elapsed-time cooldown tracking in `internal/circuit` (immune to NTP wall-clock jumps).
- Replaced `INCR` loop in Redis `swlScript` with a single `INCRBY` for `n > 1`.
- Lowered zero-dependency root `go.mod` floor to `go 1.24.0` (`store/redis`, `e2e`, and `examples` remain `go 1.26.0` per `go-redis/v9`).
- Fixed `int64` overflow in `store.Memory.AllowSlidingWindowLog` `neededToExpire` calculation and moved `cleanupWG.Wait()` inside `closeOnce.Do`.
- Fixed `errorlint` comparisons (`errors.Is`) in `limiter_test.go`, disabled `gocritic` `hugeParam` for value-config ergonomics, and documented middleware-only `WithKeyExtractor`/`WithFailStrategy` options.
- Synced `docs/algorithms.md` and benchmark hardware labels in `README.md`.

### Changed
- **Breaking (security):** `KeyByIP` now defaults to `RemoteAddr` (via `KeyByRealIP`) and ignores `X-Forwarded-For` / `X-Real-IP` unless explicitly configured with `NewTrustedIPExtractor` or `KeyByTrustedHops`. Echo middleware default key extractor likewise defaults to `rateshield.KeyByIP(c.Request())`.
- **Breaking (module split):** Redis store moved from `store` (`store.NewRedis`) to sub-module `github.com/bshome19/rateshield/store/redis` (`redis.New`).
- Redis Lua scripts now use `{hash_tag}` keys (collision-free even when keys contain `{` or `}`) to avoid Redis Cluster `CROSSSLOT` errors, and derive authoritative time from `redis.call('TIME')` instead of client timestamps.
- `store/redis` `Reset` escapes glob metacharacters in `SCAN MATCH` patterns, returns scan errors, and scans all cluster masters when backed by `*redis.ClusterClient`.
- `store.Memory` eviction upgraded from $O(N)$ full-shard scan to $O(1)$ Redis-style randomized sampling (`evictSampleSize = 32`); `Close()` now waits for the cleanup goroutine to exit via `sync.WaitGroup`.
- `middleware.DefaultErrorHandler` formats its JSON body with stack-allocated byte buffers via `strconv.AppendInt`.
- Expanded `.golangci.yml` (v2) with `bodyclose`, `errorlint`, `gocritic`, `gosec`, `nilerr`, `noctx`, `prealloc`, and `revive`.
- CI and `Makefile` now verify, lint, and run `go test -race -shuffle=on` across all modules.
- Updated `.gitignore` to exclude `*.prof` and `coverage.*`.

### Fixed
- Prevented `int64` overflow when evaluating huge request costs (`math.MaxInt64`) in `store.Memory` fixed window, sliding window counter, and sliding window log algorithms.
- Fixed potential race on the `StateOpen -> StateHalfOpen` transition in `internal/circuit/circuit.go`.
- Clamped sub-millisecond `window` and `ttl` durations in Redis Lua calls to prevent division by zero, and respected explicit `ttl` in Fixed Window and Sliding Window Counter Lua scripts.
- Closed response bodies in `middleware/fiber` tests and replaced `http.NewRequest` with `httptest.NewRequest` in `middleware/gin` tests.

> **Release note:** Sub-module `go.mod` files currently contain local `replace` directives pointing to the repository root for pre-release development. Before tagging a release (e.g., `v0.1.0` or `v1.0.0`), publish the root tag first and update sub-module `require` lines / remove `replace` directives as needed.
