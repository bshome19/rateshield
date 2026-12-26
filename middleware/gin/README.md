# rateshield for Gin

[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield/middleware/gin.svg)](https://pkg.go.dev/github.com/bshome19/rateshield/middleware/gin)

Rate limiting middleware for [Gin](https://github.com/gin-gonic/gin), part of [rateshield](https://github.com/bshome19/rateshield).

```bash
go get github.com/bshome19/rateshield/middleware/gin
```

```go
package main

import (
	"log"
	"net/http"

	"github.com/bshome19/rateshield"
	rgin "github.com/bshome19/rateshield/middleware/gin"
	"github.com/gin-gonic/gin"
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

	r := gin.Default()
	r.Use(rgin.NewSimple(limiter))
	r.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, "hello\n")
	})
	log.Fatal(r.Run(":8080"))
}
```

Requests over the limit get a `429` with a `Retry-After` header.

## Choosing what to limit by

`KeyExtractor` takes a `*gin.Context`, so you can limit by a route parameter:

```go
r.GET("/tenants/:id", rgin.New(rgin.Config{
	Limiter:      limiter,
	KeyExtractor: func(c *gin.Context) string { return "tenant:" + c.Param("id") },
}), handler)
```

Wrap the [rateshield key extractors](https://github.com/bshome19/rateshield#choosing-what-to-limit-by) in `KeyFromRequest`, for example `rgin.KeyFromRequest(rateshield.KeyByHeader("X-API-Key"))`.

## Behind a proxy

By default, clients are told apart by the address that opened the connection. Behind a load balancer or reverse proxy that is the proxy's address, so all your users would share one limit. Tell the middleware which proxies to trust:

```go
clientIP, err := rateshield.NewTrustedIPExtractor(rateshield.TrustedIPConfig{
	TrustedProxies: []string{"10.0.0.0/8"}, // your proxies' addresses
})
if err != nil {
	log.Fatal(err)
}
r.Use(rgin.New(rgin.Config{
	Limiter:      limiter,
	KeyExtractor: rgin.KeyFromRequest(clientIP),
}))
```

Gin's own `SetTrustedProxies` does not affect this middleware.

## More

- [Redis, and what happens when it goes down](https://github.com/bshome19/rateshield#when-redis-goes-down)
- [Custom responses](https://github.com/bshome19/rateshield#custom-responses)
- [Full example](https://github.com/bshome19/rateshield/tree/main/examples/gin-example)
