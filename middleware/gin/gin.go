// Package gin provides Gin rate-limiting middleware backed by RateShield.
package gin

import (
	"net/http"
	"strconv"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	gingonic "github.com/gin-gonic/gin"
)

// GinConfig holds the configuration for Gin rate limiting middleware.
type GinConfig struct {
	// Limiter is the rate limiter instance.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to KeyByIP (direct RemoteAddr) if not provided.
	// Returning an empty string ("") skips rate limiting for that request.
	KeyExtractor rateshield.KeyExtractor

	// ErrorHandler is called when rate limit is exceeded.
	ErrorHandler func(c *gingonic.Context, result *rateshield.Result)

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(c *gingonic.Context) bool
}

// Gin returns a Gin middleware for rate limiting.
func Gin(cfg GinConfig) gingonic.HandlerFunc {
	if cfg.Limiter == nil {
		return func(c *gingonic.Context) { c.Next() }
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = rateshield.KeyByIP
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = defaultGinErrorHandler
	}

	return func(c *gingonic.Context) {
		if cfg.Skip != nil && cfg.Skip(c) {
			c.Next()
			return
		}

		key := cfg.KeyExtractor(c.Request)
		if key == "" {
			c.Next()
			return
		}

		result, err := middleware.AllowRequest(c.Request.Context(), cfg.Limiter, key)
		if err != nil {
			if cfg.FailStrategy == rateshield.FailClosed {
				c.AbortWithStatusJSON(http.StatusInternalServerError, gingonic.H{"error": "rate limit store error"})
				return
			}
			c.Next()
			return
		}

		middleware.SetRateLimitHeadersValue(c.Writer, result)

		if !result.Allowed {
			var numBuf [20]byte
			c.Header("Retry-After", string(strconv.AppendInt(numBuf[:0], middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter), 10)))
			resCopy := result
			cfg.ErrorHandler(c, &resCopy)
			c.Abort()
			return
		}

		c.Next()
	}
}

func defaultGinErrorHandler(c *gingonic.Context, result *rateshield.Result) {
	retryAfterSec := middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter)
	c.JSON(http.StatusTooManyRequests, gingonic.H{
		"error":       "rate limit exceeded",
		"retry_after": retryAfterSec,
	})
}

// GinSimple is a simplified Gin middleware that uses sensible defaults.
func GinSimple(limiter rateshield.Limiter) gingonic.HandlerFunc {
	return Gin(GinConfig{
		Limiter: limiter,
	})
}
