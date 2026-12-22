// Package echo provides Echo rate-limiting middleware backed by RateShield.
package echo

import (
	"net/http"
	"strconv"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	labstackecho "github.com/labstack/echo/v4"
)

// EchoConfig holds the configuration for Echo rate limiting middleware.
type EchoConfig struct {
	// Limiter is the rate limiter instance.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to rateshield.KeyByIP(c.Request()) (direct RemoteAddr) if not provided.
	KeyExtractor func(c labstackecho.Context) string

	// ErrorHandler is called when rate limit is exceeded.
	ErrorHandler func(c labstackecho.Context, result *rateshield.Result) error

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(c labstackecho.Context) bool

	// Skipper is an alias for Skip (Echo convention).
	Skipper func(c labstackecho.Context) bool
}

// Echo returns an Echo middleware for rate limiting.
func Echo(cfg EchoConfig) labstackecho.MiddlewareFunc {
	if cfg.Limiter == nil {
		return func(next labstackecho.HandlerFunc) labstackecho.HandlerFunc { return next }
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = func(c labstackecho.Context) string {
			return rateshield.KeyByIP(c.Request())
		}
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = defaultEchoErrorHandler
	}
	skipper := cfg.Skip
	if skipper == nil {
		skipper = cfg.Skipper
	}

	return func(next labstackecho.HandlerFunc) labstackecho.HandlerFunc {
		return func(c labstackecho.Context) error {
			if skipper != nil && skipper(c) {
				return next(c)
			}

			key := cfg.KeyExtractor(c)
			if key == "" {
				return next(c)
			}

			result, err := middleware.AllowRequest(c.Request().Context(), cfg.Limiter, key)
			if err != nil {
				if cfg.FailStrategy == rateshield.FailClosed {
					return c.String(http.StatusInternalServerError, "rate limit store error")
				}
				return next(c)
			}

			middleware.SetRateLimitHeadersValue(c.Response().Writer, result)

			if !result.Allowed {
				resCopy := result
				return cfg.ErrorHandler(c, &resCopy)
			}

			return next(c)
		}
	}
}

func defaultEchoErrorHandler(c labstackecho.Context, result *rateshield.Result) error {
	retryAfterSec := middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter)
	c.Response().Header().Set("Retry-After", strconv.FormatInt(retryAfterSec, 10))
	return c.JSON(http.StatusTooManyRequests, map[string]interface{}{
		"error":       "rate limit exceeded",
		"retry_after": retryAfterSec,
	})
}

// EchoSimple is a simplified Echo middleware that uses sensible defaults.
func EchoSimple(limiter rateshield.Limiter) labstackecho.MiddlewareFunc {
	return Echo(EchoConfig{
		Limiter: limiter,
	})
}

// EchoKeyByIP returns a key extractor that uses the client IP.
func EchoKeyByIP() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.RealIP()
	}
}

// EchoKeyByHeader returns a key extractor that uses a header value.
func EchoKeyByHeader(header string) func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.Request().Header.Get(header)
	}
}

// EchoKeyByPath returns a key extractor that uses the request path.
func EchoKeyByPath() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.Request().Method + ":" + c.Path()
	}
}

// EchoKeyByIPAndPath returns a key extractor combining IP and path.
func EchoKeyByIPAndPath() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.RealIP() + ":" + c.Request().Method + ":" + c.Path()
	}
}

// EchoKeyByUserID returns a key extractor using user ID from header.
func EchoKeyByUserID(header string) func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		userID := c.Request().Header.Get(header)
		if userID == "" {
			return c.RealIP()
		}
		return "user:" + userID
	}
}

// EchoKeyByParam returns a key extractor using a URL parameter.
func EchoKeyByParam(param string) func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.Param(param)
	}
}
