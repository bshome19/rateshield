# Redis store for rateshield

[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield/store/redis.svg)](https://pkg.go.dev/github.com/bshome19/rateshield/store/redis)

Share rate limits between servers through Redis, part of [rateshield](https://github.com/bshome19/rateshield). Each check is one atomic script that uses the Redis clock, so servers with different clocks agree. It works with a single server, Redis Cluster and `redis.Ring`.

```bash
go get github.com/bshome19/rateshield/store/redis
```

## Usage

This limiter keeps working from memory while Redis is down:

```go
package main

import (
	"log"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/store"
	rstore "github.com/bshome19/rateshield/store/redis"
	"github.com/redis/go-redis/v9"
)

func main() {
	redisStore, err := rstore.New(rstore.Config{
		Client: redis.NewClient(&redis.Options{
			Addr:          "localhost:6379",
			DialTimeout:   200 * time.Millisecond,
			ReadTimeout:   200 * time.Millisecond,
			WriteTimeout:  200 * time.Millisecond,
			DialerRetries: 1,  // one attempt; the default is 5
			MaxRetries:    -1, // no retries; 0 means the default of 3
		}),
		Prefix: "myapp:", // default: "rateshield:"
	})
	if err != nil {
		log.Fatal(err)
	}

	resilient, err := store.NewFallback(store.FallbackConfig{
		Primary:             redisStore,
		FallbackScaleFactor: 0.25, // 4 servers, so each allows a quarter of the limit
	})
	if err != nil {
		log.Fatal(err)
	}
	defer resilient.Close() // also closes redisStore and its client

	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
		rateshield.WithLimit(100),
		rateshield.WithWindow(time.Minute),
		rateshield.WithStore(resilient),
	)
	if err != nil {
		log.Fatal(err)
	}
	_ = limiter // use it directly or in middleware
}
```

To block logins and other sensitive requests during an outage instead, give their limiter [`resilient.PrimaryOnly()`](https://github.com/bshome19/rateshield#block-some-endpoints-while-redis-is-down).

See [how failover works](https://github.com/bshome19/rateshield#when-redis-goes-down), or [try it with Docker](https://github.com/bshome19/rateshield/tree/main/examples/distributed).

## Make the client fail fast

After 5 failures in a row, requests skip Redis. Set [`FailureRate`](https://github.com/bshome19/rateshield#when-redis-goes-down) if they should also skip it when only some calls fail. Until then, each one waits for the Redis client, so its timeouts decide how much of an outage your users notice. In our test, each of those first requests waited:

| When Redis | go-redis defaults | Settings above |
| :--- | ---: | ---: |
| refuses connections | 0.4 s | about 1 ms |
| accepts connections but doesn't answer | 5 s | 0.2 s |

Choose timeouts longer than your slowest normal Redis call. Otherwise a slow moment looks like an outage.

## Closing the client

`Close` also closes the Redis client. If other code uses the same client, set `SkipCloseClient: true` and close it yourself.
