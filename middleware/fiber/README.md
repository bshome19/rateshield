# rateshield for Fiber

[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield/middleware/fiber.svg)](https://pkg.go.dev/github.com/bshome19/rateshield/middleware/fiber)

Rate limiting middleware for [Fiber](https://github.com/gofiber/fiber), part of [rateshield](https://github.com/bshome19/rateshield).

```bash
go get github.com/bshome19/rateshield/middleware/fiber
```

```go
package main

import (
	"log"

	"github.com/bshome19/rateshield"
	rfiber "github.com/bshome19/rateshield/middleware/fiber"
	"github.com/gofiber/fiber/v2"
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

	app := fiber.New()
	app.Use(rfiber.NewSimple(limiter))
	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString("hello\n")
	})
	log.Fatal(app.Listen(":8080"))
}
```

Requests over the limit get a `429` with a `Retry-After` header.

## Choosing what to limit by

| Key extractor | Limits by |
| :--- | :--- |
| `KeyByIP()` | Client IP (the default) |
| `KeyByPath()` | Method and path, such as `GET:/users/42`. Paths that Fiber routes alike, such as `/login` and `/LOGIN/`, share a limit |
| `KeyByIPAndPath()` | Client IP, method and path |
| `KeyByHeader("X-API-Key")` | A header, as `header:<value>`; check its value before the rate limiter |
| `KeyByUserID("X-User-ID")` | A user ID header, or the client IP without one |

`KeyExtractor` takes a `*fiber.Ctx`, so you can also write your own, for example to limit by a route parameter:

```go
app.Get("/tenants/:id", rfiber.New(rfiber.Config{
	Limiter:      limiter,
	KeyExtractor: func(c *fiber.Ctx) string { return "tenant:" + c.Params("id") },
}), handler)
```

## Behind a proxy

This middleware uses Fiber's `c.IP()`, which by default is the address that opened the connection. Behind a load balancer or reverse proxy that is the proxy's address, so all your users would share one limit. Configure Fiber to read the real one:

```go
app := fiber.New(fiber.Config{
	ProxyHeader:             "X-Real-IP", // a header your proxy always overwrites
	EnableTrustedProxyCheck: true,
	TrustedProxies:          []string{"10.0.0.0/8"}, // your proxies' addresses
})
```

**Avoid `X-Forwarded-For` here.** Most proxies append to it, and Fiber reads the part a client can fake, so clients could get around the limit. Use `X-Real-IP` set by Nginx, `CF-Connecting-IP` from Cloudflare, or another header your proxy always overwrites.

## More

- [Redis, and what happens when it goes down](https://github.com/bshome19/rateshield#when-redis-goes-down)
- [Custom responses](https://github.com/bshome19/rateshield#custom-responses)
- [Full example](https://github.com/bshome19/rateshield/tree/main/examples/fiber-example)
