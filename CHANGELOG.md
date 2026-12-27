# Changelog

All notable changes to `rateshield` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.8.0] - 2026-12-27

Stops clients from using up each other's limits, and handles partial Redis outages. **Read the upgrade notes** if you use `KeyByHeader`, `KeyByParam` or `KeyByURLParam`.

### Upgrade notes
These compile without changes but behave differently:
- **Keys from headers and route parameters:** `KeyByHeader` now returns `header:<value>`, and Echo's `KeyByParam` and Chi's `KeyByURLParam` return `param:<value>`. Update any code that uses these keys, or it will silently stop matching:
  - A `PolicyResolver` gets the new key. `strings.HasPrefix(key, "pro_")` becomes `strings.HasPrefix(key, "header:pro_")`. Without this change, customers with their own limits fall back to the default one.
  - `Reset(ctx, apiKey)` becomes `Reset(ctx, "header:"+apiKey)`.
  - Hooks get the new key too, so update log filters and dashboards.
  - Counts for these keys restart once.
- **Redis keys:** counts restart once if your store's `Prefix` contains `{` or `}`, or for keys that do. While old and new servers run side by side, they count these keys separately.
- **`NewMulti`** returns an error if two limiters with the same algorithm and name use a `FallbackStore` and its `PrimaryOnly()` store. Give them different names.

### Security
- **Breaking:** with `KeyByHeader`, Echo's `KeyByParam` and Chi's `KeyByURLParam`, a client could use up another client's limit by sending that client's IP address as the value, because requests without the header or parameter are limited by IP. Their keys now start with `header:` or `param:`.
- Redis: clients that choose their own key could pick one that clashed with the store's internal keys, such as `x:swl`. Redis then returned an error, which `FailOpen` turns into a request without a limit. This mainly affected stores with `{` or `}` in `Prefix`.

### Added
- `KeyByUserIDOr(header, fallback)` limits requests without a user ID by an extractor you choose. Behind a proxy, `KeyByUserID` puts all of them under the proxy's address, so they share one limit.
- `FallbackConfig.FailureRate` opens the circuit breaker when a share of the calls to the primary store fails, for example `0.2` for 20%. The breaker otherwise only opens after several failures in a row, so it could stay closed while one Redis Cluster node was down. It's off by default.

### Fixed
- **Breaking:** `NewMulti` didn't notice when a `FallbackStore` and its `PrimaryOnly()` store shared a quota, so each request was counted twice.
- Token buckets could return a `RetryAfter` that was slightly too short because of rounding, so a client that waited exactly that long was denied again.
- Redis `Reset` scans the database once instead of twice.

### Documentation
- How to choose `MaxEntries`, and what happens to blocked clients when the memory store is full.
- Why every limiter that shares a store needs a name.

## [0.7.2] - 2026-12-27

These fixes close ways for clients to get around a limit or fill the store. No code changes are needed. When you upgrade, counts restart once for the keys described below; all other keys keep theirs.

### Security
- **Fiber:** `KeyByPath` and `KeyByIPAndPath` gave `/login`, `/LOGIN` and `/login/` separate limits, although Fiber sends them all to the same handler by default. The key now follows the `CaseSensitive` and `StrictRouting` settings in your `fiber.Config`. Counts restart for paths with capital letters or a trailing slash.
- **Fiber:** with `FailOpen`, the default, requests whose `c.UserContext()` had ended before the limit was checked ran without being counted. They now get a `503` if they ran out of time, or a `499` if they were canceled. This only affects apps that set their own context with `SetUserContext`.
- `KeyByEndpoint`, `KeyByIPAndEndpoint` and `KeyByUserAndEndpoint` gave every made-up HTTP method its own limit, so clients could avoid the limit on routes that accept any method. Methods without a `net/http` constant, including WebDAV methods such as `PROPFIND`, now share one limit per path.
- `HEAD` requests now count as `GET` in those extractors, in Echo's `KeyByRoute` and `KeyByIPAndRoute`, and in Fiber's `KeyByPath` and `KeyByIPAndPath`. Clients could otherwise double their limit on routes that answer both.
- Clients could fill the store with huge keys, such as long paths or header values, even with `MaxEntries` set. Limiters now store keys longer than 256 bytes as a SHA-256 hash. Hooks, policy resolvers and `Reset` still use the original key. Counts restart for those keys.
- The memory store kept a request's whole URL in memory if the key was cut from it, for example with Chi's `KeyByURLParam`. It now copies the key.
- `NewTrustedIPExtractor` and `KeyByTrustedHops` skipped `X-Forwarded-For` entries that aren't IP addresses, such as `unknown`, and could then use an address the client had made up. They now use the address that opened the connection, normally your proxy's, so those clients share one limit.

## [0.7.1] - 2026-12-27

If you use the `net/http`, Chi, Gin or Echo middleware, upgrade. No code changes are needed.

### Security
- Clients could avoid a rate limit by disconnecting right after sending a request, or by resetting HTTP/2 streams. If the request was canceled before the limit was checked, the limiter returned an error, and with `FailOpen`, the default, the middleware ran the handler without counting the request. It now stops those requests: canceled ones are recorded with status `499`, and ones that ran out of time get a `503`. All earlier versions are affected. The Fiber middleware and `FailClosed` are not. If you can't upgrade yet, set `FailStrategy: rateshield.FailClosed`.

## [0.7.0] - 2026-12-27

Choose per endpoint what happens while Redis is down. There are no breaking changes, and existing code behaves as before.

### Added
- `FallbackStore.PrimaryOnly` lets you choose per endpoint what happens while Redis is down. Limiters that use it never count from memory, so with `FailClosed` they block requests, while other limiters on the same `FallbackStore` keep going. Both share one circuit breaker, so once it opens, blocked requests fail at once instead of waiting for Redis to time out. Thanks to Darshan Turakhia for the suggestion.
- The `examples/distributed` demo has a `/login` page that is blocked while Redis is down.

### Fixed
- Docs: `FailClosed` has no effect on a limiter that uses a `FallbackStore` directly, because memory takes over and nothing fails. The documentation recommended `FailClosed` for login pages without saying so. If you use both together, switch that limiter to `PrimaryOnly`.

## [0.6.2] - 2026-12-27

Fixes only: there are no API changes, and upgrading needs no changes to your code.

### Fixed
- `store.MemoryConfig.MaxEntries` close to the largest `int` overflowed and capped the store at 64 entries. It now works as a very high limit.

### Security
- `middleware/gin` and `middleware/echo` now require `golang.org/x/net` v0.64.0, which fixes two known vulnerabilities. RateShield doesn't call the affected code, but security scanners may have reported the old version.

## [0.6.1] - 2026-12-26

Documentation and examples only: the library behaves exactly as in v0.6.0. If you use Fiber behind a proxy, read the first item under Fixed.

### Added
- Runnable examples on pkg.go.dev for basic use, middleware, limits per customer, Redis and failover, and a README for each sub-module.
- The `examples/distributed` demo now shows Redis failover between two servers, with a Docker Compose file. It reads `REDIS_ADDR` instead of `REDIS_URL`.
- A security policy for reporting vulnerabilities privately, and a contributing guide.

### Changed
- The README is rewritten for new users, with a comparison of similar libraries and a guide to running behind a proxy. Speed and accuracy claims that had no source are replaced with measured benchmarks.

### Fixed
- **Security (docs):** the advice for Fiber behind a proxy was incomplete. With `ProxyHeader` set to `X-Forwarded-For`, clients can still get around limits by sending that header themselves, even with `EnableTrustedProxyCheck` and `TrustedProxies`, if the proxy appends to it. Use a header your proxy always overwrites, such as `X-Real-IP`. The `KeyExtractor` comment in `middleware/fiber` is corrected too.
- Docs: the Redis client settings we suggest now turn off go-redis retries. With the defaults, each request before the circuit breaker opened could wait 5 seconds or more for a Redis that hangs.

## [0.6.0] - 2026-12-26

### Added
- `NewMulti` combines several limiters into one that allows a request only if all of them do, such as 10 per second and 1,000 per day. It works with every middleware. Limiters are checked in the order given until one denies the request, so put the shortest window first. With Redis, each limiter adds a round trip.

### Changed
- **Breaking:** `middleware.SetRateLimitHeaders` takes a `rateshield.Result` instead of a `*rateshield.Result`, like the rest of the API since v0.5.0.
- The docs no longer call the `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset` headers modern. They come from an early IETF draft and are still sent unchanged.

### Deprecated
- `middleware.SetRateLimitHeadersValue`, now that `SetRateLimitHeaders` does the same. It will be removed in v1.0.0.

## [0.5.0] - 2026-12-26

Safer defaults: settings that silently left an application without limits now fail loudly or keep limiting.
Simpler core API: one way to call a limiter, and stores, hooks and policy resolvers that can gain features without breaking again.
Clearer middleware: separate handlers for denied requests and store failures, and names that say what they do.
Upgrade the root module, `store/redis` and the middleware modules together; v0.4.0 sub-modules do not compile with this version.

### Upgrade notes
These compile without changes but behave differently:
- **Closing stores:** `limiter.Close()` no longer closes a store you passed in. Close the store yourself, or its connections and goroutines stay open.
- **Requests without a key:** when a `KeyExtractor` returns `""`, the request is limited by client IP. If you returned `""` to exempt requests, use `Skip` instead.
- **IPv6 clients:** `KeyByIP`, `KeyByTrustedHops`, `NewTrustedIPExtractor`, the middleware defaults and Fiber's IP extractors group IPv6 clients by `/64`, so their keys change and their quotas start fresh. For exact addresses, use `KeyByExactIP`, or `IPv6PrefixBits: 128` behind a proxy.
- **Store failures:** with `FailClosed`, blocked requests get a 503 instead of a 500. Update alerts or clients that look for the 500.
- **Nil limiters:** creating middleware with a nil `Limiter` panics. Check the error from `rateshield.New`.
- **Proxy settings:** `NewTrustedIPExtractor` returns an error for empty, conflicting or invalid settings that it used to accept. Check it at startup.

These need code changes:

| Before | After |
| :--- | :--- |
| `AllowFast(ctx, key)`, `AllowNFast(ctx, key, n)` | `Allow(ctx, key)`, `AllowN(ctx, key, n)` |
| `var res *rateshield.Result` holding a result of `Allow` | `var res rateshield.Result`; on error it is the zero value, not `nil` |
| `HookFuncs{OnDenyFunc: func(key string, res Result) {…}}` | `Hooks{OnDeny: func(ctx context.Context, key string, res Result) {…}}` |
| `HookFuncs{OnFallbackFunc: f}` | `store.FallbackConfig{OnFallback: f}` |
| `func(key string) (Policy, bool)` as a `PolicyResolver` | `func(ctx context.Context, key string) (Policy, bool)` |
| `FallbackConfig` callbacks `func(err error)` and `func(key string, err error)` | the same with `ctx context.Context` first |
| `fb := store.NewFallback(cfg)` | `fb, err := store.NewFallback(cfg)` |
| `rateshield.WithFailStrategy(…)`, `rateshield.WithKeyExtractor(…)` | `FailStrategy` and `KeyExtractor` on the middleware config |
| `s.AllowFixedWindow(ctx, key, limit, window, n, ttl)` | `s.AllowFixedWindow(ctx, store.WindowRequest{Key: key, Limit: limit, Window: window, Cost: n, TTL: ttl})` |
| `s.AllowTokenBucket(ctx, key, rate, capacity, n, ttl)` | `s.AllowTokenBucket(ctx, store.TokenBucketRequest{Key: key, Rate: rate, Capacity: capacity, Cost: n, TTL: ttl})` |
| `ErrorHandler: func(w, r, result *rateshield.Result)` in a middleware config | `DeniedHandler: func(w, r, result rateshield.Result)`, likewise for Gin, Echo and Fiber |
| `KeyExtractor: rateshield.KeyByHeader("X-API-Key")` with Gin | `KeyExtractor: rgin.KeyFromRequest(rateshield.KeyByHeader("X-API-Key"))` |

Custom stores and custom limiters need their method signatures changed the same way.

These old names still work and will be removed in v1.0.0:

| Deprecated | Use |
| :--- | :--- |
| `rateshield.SlidingWindow`, `SlidingWindowConfig`, `NewSlidingWindow`, `SlidingWindowAlgorithm` | `SlidingWindowLog`, `SlidingWindowLogConfig`, `NewSlidingWindowLog`, `SlidingWindowLogAlgorithm` |
| `rateshield.KeyByRealIP`, which never read `X-Real-IP` | `KeyByExactIP` |
| the `algorithms` package | the `rateshield` package; `algorithms.NewSlidingWindow` is `rateshield.NewSlidingWindowLog` |
| `middleware.DefaultErrorHandler` | `DefaultDeniedHandler` |
| `GinConfig`, `Gin`, `GinSimple`, and the same for Chi, Echo and Fiber | `Config`, `New`, `NewSimple` in the same package |
| `chi.ChiKeyByURLParam` | `chi.KeyByURLParam` |
| `chi.ChiRateLimit`, `ChiOption` and the `WithChi…` options | `chi.New` with `chi.Config` |
| `echo.EchoKeyByPath`, `EchoKeyByIPAndPath`, which use the route template | `echo.KeyByRoute`, `KeyByIPAndRoute` |
| `fiber.FiberKeyByRoute`, `FiberKeyByIPAndRoute`, which use the raw path | `fiber.KeyByPath`, `KeyByIPAndPath` |
| other `EchoKeyBy…` and `FiberKeyBy…` functions | the same name without `Echo` or `Fiber` |

### Security
- **Missing header lifted the limit:** with `KeyByHeader` and similar extractors, a client could avoid the limit by leaving the header out. Chi's `ChiKeyByURLParam` never limited anything when attached with `Use` on a top-level router. Both now limit by client IP.
- **IPv6 rotation:** one client could avoid IP limits by changing address within its own `/64`, directly or behind a proxy.
- **Fiber keys were overwritten:** Fiber reuses the memory behind strings such as `c.Get(...)`, so keys kept by the in-memory store changed after the request. With `FiberKeyByHeader`, a client could regain its quota by opening another connection. Keys are now copied.
- **Invalid policies lifted the limit:** when a `PolicyResolver` returned an unusable policy such as `Limit: 0`, requests failed with an error, which middleware allows by default. The limiter's own limits now apply, and `Hooks.OnError` receives `ErrInvalidConfig`.
- `KeyByUserAndEndpoint` prefixes user IDs with `user:`, so a user ID cannot match another client's IP address.

### Added
- `StoreErrorHandler` on every middleware config, for the response when the store fails and `FailClosed` blocks the request. Setting it without `FailClosed` panics, because it would never run.
- `KeyFromRequest` in `middleware/gin`, which adapts extractors that take an `*http.Request`.
- `store.ErrInvalidCost`, the same error as `rateshield.ErrInvalidCost`. The memory, Redis and fallback stores return it for a `Cost` below 1, so a forgotten field is an error instead of a free request.

### Changed
- **Breaking:** the middleware `ErrorHandler` is named `DeniedHandler` and receives a `Result` instead of a `*Result`.
- **Breaking:** `FailClosed` middleware responds with 503 instead of 500 when the store fails.
- **Breaking:** Gin's `KeyExtractor` takes a `*gin.Context`, so it can read route parameters.
- **Breaking:** `Allow` and `AllowN` return `Result` instead of `*Result`, without allocating it on the heap.
- **Breaking:** `Store` methods take a `TokenBucketRequest` or `WindowRequest` instead of up to six positional arguments, so fields can be added later without breaking custom stores.
- **Breaking:** `Hooks` is a struct of optional functions instead of an interface.
- **Breaking:** hooks, `PolicyResolver`, `FallbackConfig.OnPrimaryError` and `FallbackConfig.OnFallback` receive the request's `context.Context`.
- **Breaking:** `limiter.Close()` closes only a store that `New` created. Closing one limiter used to break every other limiter sharing its store.
- **Breaking:** middleware panics when created with a nil `Limiter` instead of allowing all requests.
- **Breaking:** `store.NewFallback` returns `(*FallbackStore, error)`. It rejects a nil `Primary` and a `FallbackScaleFactor` outside 0 to 1, such as `4` instead of `0.25`.
- **Breaking:** `NewTrustedIPExtractor` returns `ErrInvalidConfig` when nothing is trusted, `TrustedHops` is negative or combined with trusted proxies, or a prefix is invalid.
- `KeyByIPv6Prefix` with a nil base masks the exact client address, and `MaskIPv6` can widen an IPv6 prefix.

### Deprecated
- The `algorithms` package, which repeats the root package, Chi's functional options, and the names listed in the upgrade notes. They will be removed in v1.0.0.

### Removed
- **Breaking:** `FastLimiter`, `AllowFast`, `AllowNFast` and `middleware.AllowRequest`. `Allow` and `AllowN` now do the same.
- **Breaking:** `HookFuncs` and `Hooks.OnFallback`, which no limiter called. Use `store.FallbackConfig.OnFallback`.
- **Breaking:** `store.State`, `store.LegacyStore` and the `Get`, `Set` and `Increment` methods of the memory and Redis stores, which no limiter used.
- **Breaking:** `ErrRateLimitExceeded` and `ErrStoreUnavailable`, which were never returned. Check `Result.Allowed`, or any non-nil error.
- **Breaking:** the exported `Options`, `DefaultOptions` and `Options.Apply`. Pass `With…` options to `New`.
- **Breaking:** `WithFailStrategy`, `WithKeyExtractor` and the matching `Options` fields. `New` ignored them, so `WithFailStrategy(FailClosed)` still failed open. Set `FailStrategy` and `KeyExtractor` on the middleware config.

## [0.4.0] - 2026-12-26

### Security
- **Token bucket limit bypass:** state was dropped after `TTL` (default 1 hour) even when the bucket needed longer to refill, so clients could regain a full burst early. A 100/day bucket allowed about 2,000 requests in 20 hours to a client bursting every 61 minutes. Affects v0.1.0 to v0.3.0 when `Capacity / Rate` exceeds `TTL`. The TTL is now raised to cover a full refill, including for scaled `FallbackStore` buckets, so long-refill keys stay in storage longer. Upgrading the root module fixes both the memory and Redis stores.

### Added
- `WithName` option and `Name` field on all limiter configs, which namespace a limiter's keys so that limiters sharing a store keep separate quotas. Unnamed limiters keep their existing keys. Named limiters allocate once per call to build the store key, and `FallbackConfig.OnFallback` receives the namespaced key.

### Changed
- **Breaking:** `New` returns `ErrInvalidConfig` for options the selected algorithm ignores: `WithLimit` / `WithWindow` with token bucket (the default algorithm), and `WithRate` / `WithCapacity` with window algorithms. Previously `New(WithLimit(100))` silently built a 10/s token bucket with a burst of 20.
- `store.Memory` keeps separate state per algorithm for the same key, matching Redis. `MaxEntries` counts each algorithm's entry separately, and `Get` / `Set` / `Increment` no longer see or modify limiter state.

### Fixed
- Sliding window counter `RetryAfter` (memory and Redis) is now the earliest time the same request can succeed. It previously reported the end of the window, which could be too short or too long. Redis users also need `store/redis` v0.4.0 for this fix.
- `New` no longer leaks a cleanup goroutine when the configuration is invalid.

## [0.3.0] - 2026-12-23

### Added
- Public `store.CircuitState` (`CircuitClosed`, `CircuitOpen`, `CircuitHalfOpen`) and `FallbackStore.BreakerState()` so external callers can observe circuit state without importing `internal/circuit`.
- Automated release workflow (`.github/workflows/release.yml`), `Makefile` release targets (`release-root`, `release-bump`, `release-submodules`, `check`, `fuzz`, `fmt-check`, `vuln`), and streamlined release guide (`docs/releasing.md`).

### Changed
- Deprecated `FallbackStore.Breaker()` (scheduled for removal in `v1.0.0` in favor of `BreakerState()`).
- Matched `store.Memory.AllowTokenBucket` TTL behavior to Redis `tbScript`: denied requests do not extend `expiresAt`, and brand-new keys denied on arrival are not retained.
- Excluded `e2e/` (test-only module) from the per-module coverage summary table in `.github/workflows/ci.yml` while keeping it in the `-race -shuffle=on` test loop.

### Fixed
- Short-circuited `requested > limit` before `ZRANGE` in Redis `swlScript` and switched to overflow-safe `count - (limit - requested)` math, preventing `ERR value is not an integer or out of range` on `math.MaxInt64` costs.
- Clamped `retry_after_ms` and `reset_after_ms` to `maxDurationMs` (`math.MaxInt64 / 1e6`) in Redis `tbScript` and clamped durations in `parseEvalResult` (`clampMillisToDuration`) to prevent overflow on extreme tiny rates (e.g., `1e-12`).
- Updated `middleware.DefaultErrorHandler` to emit HTTP `429 Too Many Requests` with `Retry-After: 1` when `result == nil` (instead of returning without writing a status code).
- Checked the error returned by `limiter.Allow` in `examples/basic/main.go`.

## [0.2.0] - 2026-12-22

### Added
- Generation-scoped circuit breaker API (`AllowWithGeneration`, `ReportSuccessGen`, `ReportFailureGen`, `ReleaseProbeGen`) closing the half-open ABA race; wired into `store.FallbackStore`.
- `WithChiFailStrategy` option in `middleware/chi`.
- Go `1.24.x` CI job covering the root module and `middleware/chi`, pinned `govulncheck` (`v1.11.0`), and per-module coverage reporting in `.github/workflows/ci.yml`.
- Circuit-breaker recovery test (open -> half-open -> closed) in `e2e/chaos_test.go`, plus unit regression tests for `NaN`/`Inf` rates, window overflow, dynamic `SlidingWindow` TTL, `hash/maphash` / `Memory` hardening, half-open ABA safety, `Primary: nil` fallback scaling, Redis `fwScript`/`tbScript`/braced-prefix `Reset`, `DefaultErrorHandler(nil)`, and `ChiKeyByURLParam`.

### Changed
- Replaced unseeded `fnv1a` shard hashing in `store.Memory` with per-instance seeded `hash/maphash` (eliminates single-shard HashDoS while keeping `0 B/op`, `0 allocs/op`).
- Switched `store.Memory.AllowSlidingWindowLog` cutoff to `sort.Search` ($O(\log N)$), zeroed evicted slice tails with `clear()`, clamped `window <= 0` to `1ms`, and enforced a `window` floor on `expiresAt`.
- Refactored Redis `fwScript` to check `requested <= limit and count <= (limit - requested)` before `INCRBY` (eliminating write amplification, zombie keys, and overflow errors) and updated `swcScript` / `swlScript` with overflow-safe checks.
- Updated Redis `tbScript` to skip `HSET`/`PEXPIRE` when denied without refill (no write amplification or TTL extension under DDoS).
- Updated `store/redis` `Reset` to scan only `:fw:*` and `:swc:*` plus directly unlink `fullKey`, `:swl`, and `:swl:seq` using batched `UNLINK` (eliminates braced-prefix sibling collisions and avoids blocking deletes). Modernized `parseEvalResult` from `interface{}` to `any`.
- Reconciled `EchoKeyByIP`, `EchoKeyByIPAndPath`, and `EchoKeyByUserID` to use `rateshield.KeyByIP(c.Request())`, invoked both `Skip` and `Skipper` when both are set, and replaced `map[string]interface{}{}` with stack-allocated `c.JSONBlob`.
- Removed silent URL query-parameter fallback from `ChiKeyByURLParam` to prevent cache-busting bypasses.
- Set `Retry-After` consistently before invoking custom `ErrorHandler`s in `stdlib`, `gin`, and `echo` (matching `fiber`).
- Removed redundant unexported `setRateLimitHeaders` / `defaultErrorHandler` wrappers in `middleware`.
- Lowered `middleware/chi/go.mod` to `go 1.24.0` and documented per-module Go requirements in `README.md`.
- Closed stores/clients, checked `apiLimiter` errors, and added `ReadHeaderTimeout` / `ReadTimeout` across `e2e/` and `examples/`.
- **Note on `.golangci.yml`:** `gocritic` `hugeParam` is already disabled by default in `golangci-lint` v2 (explicitly listing it emits a warning), so it is intentionally omitted from `.golangci.yml`.

### Fixed
- Rejected `NaN` and `Inf` rates in `NewTokenBucket`, `TokenBucket.AllowNFast`, and `store/redis` `AllowTokenBucket`; guarded `store.Memory.AllowTokenBucket` against `NaN`/`Inf` rates and `time.Duration` overflow via `secondsToDuration`.
- Guarded `window * 2` against `time.Duration` overflow in `NewFixedWindow`, `NewSlidingWindowCounter`, and `NewSlidingWindow`, and prevented dynamic `PolicyResolver` overrides with `p.TTL == 0` from leaving `SlidingWindow` with `ttl < window`.
- Guarded `Set` against `state == nil` in both `store.Memory` and `store/redis`, and checked `ctx.Err()` consistently in `store.Memory` `Get`, `Set`, `Increment`, and `Reset`.
- Prevented `FallbackStore` from scaling secondary limits when `Primary == nil`.
- Added `result == nil` guard in `middleware.DefaultErrorHandler`.
- Guarded `TestMemory_ShardCacheLinePadding` to 64-bit architectures only.

## [0.1.0] - 2026-12-22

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

