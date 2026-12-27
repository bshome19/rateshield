// Package gin provides Gin rate-limiting middleware backed by RateShield.
package gin

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	gingonic "github.com/gin-gonic/gin"
)

// Config holds the configuration for Gin rate limiting middleware.
type Config struct {
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to rateshield.KeyByIP (direct RemoteAddr) if not provided.
	// If it returns an empty string, the client IP is used instead. Use Skip to exempt requests.
	// Use KeyFromRequest for extractors that take an *http.Request, such as rateshield.KeyByHeader.
	KeyExtractor func(c *gingonic.Context) string

	// DeniedHandler responds to requests over the limit. The rate limit and Retry-After headers
	// are already set, and the request is aborted afterwards. Defaults to a JSON 429 response.
	DeniedHandler func(c *gingonic.Context, result rateshield.Result)

	// StoreErrorHandler responds to requests blocked because the limiter's store failed. It requires
	// FailStrategy: FailClosed, since FailOpen lets those requests through; creating the middleware
	// panics otherwise. The request is aborted afterwards. Defaults to a 503 response.
	// To observe store errors, use rateshield.Hooks.
	StoreErrorHandler func(c *gingonic.Context, err error)

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	// Requests whose context has ended, such as those from clients that disconnected, are never let through.
	// With a store.FallbackStore, FailClosed only takes effect on the store from its PrimaryOnly method.
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(c *gingonic.Context) bool
}

// New returns a Gin middleware for rate limiting.
// It panics for a nil Limiter, or a StoreErrorHandler without FailClosed.
func New(cfg Config) gingonic.HandlerFunc {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.StoreErrorHandler != nil && cfg.FailStrategy != rateshield.FailClosed {
		panic("rateshield: StoreErrorHandler is only used with FailStrategy: rateshield.FailClosed")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = KeyFromRequest(rateshield.KeyByIP)
	}
	if cfg.DeniedHandler == nil {
		cfg.DeniedHandler = defaultDeniedHandler
	}
	if cfg.StoreErrorHandler == nil {
		cfg.StoreErrorHandler = defaultStoreErrorHandler
	}

	return func(c *gingonic.Context) {
		if cfg.Skip != nil && cfg.Skip(c) {
			c.Next()
			return
		}

		key := cfg.KeyExtractor(c)
		if key == "" {
			key = rateshield.KeyByIP(c.Request)
		}

		result, err := cfg.Limiter.Allow(c.Request.Context(), key)
		if err != nil {
			if cfg.FailStrategy == rateshield.FailClosed {
				cfg.StoreErrorHandler(c, err)
				c.Abort()
				return
			}
			if ctxErr := c.Request.Context().Err(); ctxErr != nil {
				c.AbortWithStatus(doneStatus(ctxErr))
				return
			}
			c.Next()
			return
		}

		middleware.SetRateLimitHeaders(c.Writer, result)

		if !result.Allowed {
			var numBuf [20]byte
			c.Header("Retry-After", string(strconv.AppendInt(numBuf[:0], middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter), 10)))
			cfg.DeniedHandler(c, result)
			c.Abort()
			return
		}

		c.Next()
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

func defaultStoreErrorHandler(c *gingonic.Context, _ error) {
	c.JSON(http.StatusServiceUnavailable, gingonic.H{"error": "rate limit store error"})
}

func defaultDeniedHandler(c *gingonic.Context, result rateshield.Result) {
	retryAfterSec := middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter)
	c.JSON(http.StatusTooManyRequests, gingonic.H{
		"error":       "rate limit exceeded",
		"retry_after": retryAfterSec,
	})
}

// NewSimple is a simplified Gin middleware that uses sensible defaults.
func NewSimple(limiter rateshield.Limiter) gingonic.HandlerFunc {
	return New(Config{
		Limiter: limiter,
	})
}

// KeyFromRequest adapts an extractor that takes an *http.Request, such as rateshield.KeyByHeader("X-API-Key")
// or one from rateshield.NewTrustedIPExtractor, for use as Config.KeyExtractor.
func KeyFromRequest(extract rateshield.KeyExtractor) func(c *gingonic.Context) string {
	return func(c *gingonic.Context) string {
		return extract(c.Request)
	}
}
