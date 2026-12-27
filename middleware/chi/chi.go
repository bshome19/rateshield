// Package chi provides Chi router rate-limiting middleware backed by RateShield.
package chi

import (
	"net/http"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	chiv5 "github.com/go-chi/chi/v5"
)

// Config holds the configuration for Chi rate limiting middleware.
type Config = middleware.Config

// New returns a Chi-compatible middleware for rate limiting.
// It panics for a nil Limiter, or a StoreErrorHandler without FailClosed.
func New(cfg Config) func(http.Handler) http.Handler {
	return middleware.Stdlib(cfg)
}

// NewSimple is a simplified Chi middleware that uses sensible defaults.
func NewSimple(limiter rateshield.Limiter) func(http.Handler) http.Handler {
	return New(Config{
		Limiter: limiter,
	})
}

// KeyByURLParam returns a key extractor that uses a Chi URL route parameter, as "param:<value>".
// It intentionally does NOT fall back to URL query parameters, preventing query-string
// cache-busting rate-limit bypasses when attached as middleware.
//
// Attach the middleware with router.With(...) or in a router.Group(...), so that it runs after Chi has
// matched the parameter. Middleware added by Use on a top-level router runs before matching: the
// parameter is still unknown, and requests are limited by client IP instead.
func KeyByURLParam(param string) rateshield.KeyExtractor {
	return func(r *http.Request) string {
		value := chiv5.URLParam(r, param)
		if value == "" {
			return ""
		}
		return "param:" + value // so that it can't match an IP address, the key without the parameter
	}
}
