// Package echo provides Echo rate-limiting middleware backed by RateShield.
package echo

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	labstackecho "github.com/labstack/echo/v4"
)

// Config holds the configuration for Echo rate limiting middleware.
type Config struct {
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to rateshield.KeyByIP(c.Request()) (direct RemoteAddr) if not provided.
	// If it returns an empty string, the client IP is used instead. Use Skip to exempt requests.
	KeyExtractor func(c labstackecho.Context) string

	// DeniedHandler responds to requests over the limit. The rate limit and Retry-After headers
	// are already set. Defaults to a JSON 429 response.
	DeniedHandler func(c labstackecho.Context, result rateshield.Result) error

	// StoreErrorHandler responds to requests blocked because the limiter's store failed. It requires
	// FailStrategy: FailClosed, since FailOpen lets those requests through; creating the middleware
	// panics otherwise. Defaults to a 503 response. To observe store errors, use rateshield.Hooks.
	StoreErrorHandler func(c labstackecho.Context, err error) error

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	// Requests whose context has ended, such as those from clients that disconnected, are never let through.
	// With a store.FallbackStore, FailClosed only takes effect on the store from its PrimaryOnly method.
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(c labstackecho.Context) bool

	// Skipper is an alias for Skip (Echo convention).
	Skipper func(c labstackecho.Context) bool
}

// New returns an Echo middleware for rate limiting.
// It panics for a nil Limiter, or a StoreErrorHandler without FailClosed.
func New(cfg Config) labstackecho.MiddlewareFunc {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.StoreErrorHandler != nil && cfg.FailStrategy != rateshield.FailClosed {
		panic("rateshield: StoreErrorHandler is only used with FailStrategy: rateshield.FailClosed")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = func(c labstackecho.Context) string {
			return rateshield.KeyByIP(c.Request())
		}
	}
	if cfg.DeniedHandler == nil {
		cfg.DeniedHandler = defaultDeniedHandler
	}
	if cfg.StoreErrorHandler == nil {
		cfg.StoreErrorHandler = defaultStoreErrorHandler
	}
	return func(next labstackecho.HandlerFunc) labstackecho.HandlerFunc {
		return func(c labstackecho.Context) error {
			if (cfg.Skip != nil && cfg.Skip(c)) || (cfg.Skipper != nil && cfg.Skipper(c)) {
				return next(c)
			}

			key := cfg.KeyExtractor(c)
			if key == "" {
				key = rateshield.KeyByIP(c.Request())
			}

			result, err := cfg.Limiter.Allow(c.Request().Context(), key)
			if err != nil {
				if cfg.FailStrategy == rateshield.FailClosed {
					return cfg.StoreErrorHandler(c, err)
				}
				if ctxErr := c.Request().Context().Err(); ctxErr != nil {
					return c.NoContent(doneStatus(ctxErr))
				}
				return next(c)
			}

			middleware.SetRateLimitHeaders(c.Response().Writer, result)

			if !result.Allowed {
				var numBuf [20]byte
				c.Response().Header().Set("Retry-After", string(strconv.AppendInt(numBuf[:0], middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter), 10)))
				return cfg.DeniedHandler(c, result)
			}

			return next(c)
		}
	}
}

// doneStatus is the response to a request that was not checked because its context ended first. Letting
// it through would allow clients to avoid the limit by disconnecting early.
func doneStatus(ctxErr error) int {
	if errors.Is(ctxErr, context.Canceled) {
		return 499 // client closed request, as logged by Nginx; the client never sees it
	}
	return http.StatusServiceUnavailable
}

func defaultStoreErrorHandler(c labstackecho.Context, _ error) error {
	return c.String(http.StatusServiceUnavailable, "rate limit store error")
}

func defaultDeniedHandler(c labstackecho.Context, result rateshield.Result) error {
	retryAfterSec := middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter)
	var bodyBuf [64]byte
	body := append(bodyBuf[:0], `{"error":"rate limit exceeded","retry_after":`...)
	body = strconv.AppendInt(body, retryAfterSec, 10)
	body = append(body, '}')
	return c.JSONBlob(http.StatusTooManyRequests, body)
}

// NewSimple is a simplified Echo middleware that uses sensible defaults.
func NewSimple(limiter rateshield.Limiter) labstackecho.MiddlewareFunc {
	return New(Config{
		Limiter: limiter,
	})
}

// KeyByIP returns a spoof-resistant key extractor using direct RemoteAddr
// via rateshield.KeyByIP. Behind a reverse proxy, use rateshield.NewTrustedIPExtractor instead.
func KeyByIP() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return rateshield.KeyByIP(c.Request())
	}
}

// KeyByHeader returns a key extractor that uses a header value, as "header:<value>".
func KeyByHeader(header string) func(c labstackecho.Context) string {
	extract := rateshield.KeyByHeader(header)
	return func(c labstackecho.Context) string {
		return extract(c.Request())
	}
}

// KeyByRoute returns a key extractor using the HTTP method and Echo's route template (c.Path()).
// HEAD counts as GET.
func KeyByRoute() func(c labstackecho.Context) string {
	return route
}

// KeyByIPAndRoute returns a key extractor combining direct RemoteAddr (via rateshield.KeyByIP),
// and the method and route template from KeyByRoute. Behind a reverse proxy, configure
// rateshield.NewTrustedIPExtractor instead.
func KeyByIPAndRoute() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return rateshield.KeyByIP(c.Request()) + ":" + route(c)
	}
}

func route(c labstackecho.Context) string {
	method := c.Request().Method
	if method == http.MethodHead {
		method = http.MethodGet // otherwise HEAD would double the limit of routes that accept both
	}
	return method + ":" + c.Path()
}

// KeyByUserID returns a key extractor using user ID from header, falling back to
// direct RemoteAddr (via rateshield.KeyByIP) when the header is absent. Behind a reverse proxy, call
// an extractor from rateshield.KeyByUserIDOr with c.Request() instead.
func KeyByUserID(header string) func(c labstackecho.Context) string {
	extract := rateshield.KeyByUserID(header)
	return func(c labstackecho.Context) string {
		return extract(c.Request())
	}
}

// KeyByParam returns a key extractor using a URL parameter, as "param:<value>".
func KeyByParam(param string) func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		value := c.Param(param)
		if value == "" {
			return ""
		}
		return "param:" + value // so that it can't match an IP address, the key without the parameter
	}
}
