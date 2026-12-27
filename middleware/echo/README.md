# rateshield for Echo

[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield/middleware/echo.svg)](https://pkg.go.dev/github.com/bshome19/rateshield/middleware/echo)

Rate limiting middleware for [Echo](https://github.com/labstack/echo), part of [rateshield](https://github.com/bshome19/rateshield).

```bash
go get github.com/bshome19/rateshield/middleware/echo
```

```go
package main

import (
	"log"
	"net/http"

	"github.com/bshome19/rateshield"
	recho "github.com/bshome19/rateshield/middleware/echo"
	"github.com/labstack/echo/v4"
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

	e := echo.New()
	e.Use(recho.NewSimple(limiter))
	e.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, "hello\n")
	})
	log.Fatal(e.Start(":8080"))
}
```

Requests over the limit get a `429` with a `Retry-After` header.

## Choosing what to limit by

| Key extractor | Limits by |
| :--- | :--- |
| `KeyByIP()` | Client IP (the default) |
| `KeyByRoute()` | Method and route template, such as `GET /users/:id` |
| `KeyByIPAndRoute()` | Client IP, method and route template |
| `KeyByParam("id")` | A route parameter, as `param:<value>` |
| `KeyByHeader("X-API-Key")` | A header, as `header:<value>`; check its value before the rate limiter |
| `KeyByUserID("X-User-ID")` | A user ID header, or the client IP without one |

## Behind a proxy

By default, clients are told apart by the address that opened the connection. Behind a load balancer or reverse proxy that is the proxy's address, so all your users would share one limit. Tell the middleware which proxies to trust:

```go
clientIP, err := rateshield.NewTrustedIPExtractor(rateshield.TrustedIPConfig{
	TrustedProxies: []string{"10.0.0.0/8"}, // your proxies' addresses
})
if err != nil {
	log.Fatal(err)
}
e.Use(recho.New(recho.Config{
	Limiter:      limiter,
	KeyExtractor: func(c echo.Context) string { return clientIP(c.Request()) },
}))
```

Echo's own `IPExtractor` does not affect this middleware.

## More

- [Redis, and what happens when it goes down](https://github.com/bshome19/rateshield#when-redis-goes-down)
- [Custom responses](https://github.com/bshome19/rateshield#custom-responses)
- [Full example](https://github.com/bshome19/rateshield/tree/main/examples/echo-example)
