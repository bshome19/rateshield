# rateshield for Chi

[![Go Reference](https://pkg.go.dev/badge/github.com/bshome19/rateshield/middleware/chi.svg)](https://pkg.go.dev/github.com/bshome19/rateshield/middleware/chi)

Rate limiting middleware for [Chi](https://github.com/go-chi/chi), part of [rateshield](https://github.com/bshome19/rateshield).

```bash
go get github.com/bshome19/rateshield/middleware/chi
```

```go
package main

import (
	"log"
	"net/http"

	"github.com/bshome19/rateshield"
	rchi "github.com/bshome19/rateshield/middleware/chi"
	"github.com/go-chi/chi/v5"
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

	r := chi.NewRouter()
	r.Use(rchi.NewSimple(limiter))
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello\n"))
	})
	log.Fatal(http.ListenAndServe(":8080", r))
}
```

Requests over the limit get a `429` with a `Retry-After` header.

## Choosing what to limit by

Every [rateshield key extractor](https://github.com/bshome19/rateshield#choosing-what-to-limit-by) works with Chi. `KeyByURLParam` limits by a route parameter, with the key `param:<value>`:

```go
r.With(rchi.New(rchi.Config{
	Limiter:      limiter,
	KeyExtractor: rchi.KeyByURLParam("tenantID"),
})).Get("/tenants/{tenantID}", handler)
```

Attach it with `With` or inside a `Group`, as above. Middleware added by `Use` on the top-level router runs before Chi knows the parameter, so requests would be limited by client IP instead.

## Behind a proxy

By default, clients are told apart by the address that opened the connection. Behind a load balancer or reverse proxy that is the proxy's address, so all your users would share one limit. Tell the middleware which proxies to trust:

```go
clientIP, err := rateshield.NewTrustedIPExtractor(rateshield.TrustedIPConfig{
	TrustedProxies: []string{"10.0.0.0/8"}, // your proxies' addresses
})
if err != nil {
	log.Fatal(err)
}
r.Use(rchi.New(rchi.Config{Limiter: limiter, KeyExtractor: clientIP}))
```

## More

- [Redis, and what happens when it goes down](https://github.com/bshome19/rateshield#when-redis-goes-down)
- [Custom responses](https://github.com/bshome19/rateshield#custom-responses)
- [Full example](https://github.com/bshome19/rateshield/tree/main/examples/chi-example)
