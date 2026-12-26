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
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to rateshield.KeyByIP(c.Request()) (direct RemoteAddr) if not provided.
	// If it returns an empty string, the client IP is used instead. Use Skip to exempt requests.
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

// Echo returns an Echo middleware for rate limiting. It panics if cfg.Limiter is nil.
func Echo(cfg EchoConfig) labstackecho.MiddlewareFunc {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = func(c labstackecho.Context) string {
			return rateshield.KeyByIP(c.Request())
		}
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = defaultEchoErrorHandler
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

			result, err := middleware.AllowRequest(c.Request().Context(), cfg.Limiter, key)
			if err != nil {
				if cfg.FailStrategy == rateshield.FailClosed {
					return c.String(http.StatusInternalServerError, "rate limit store error")
				}
				return next(c)
			}

			middleware.SetRateLimitHeadersValue(c.Response().Writer, result)

			if !result.Allowed {
				var numBuf [20]byte
				c.Response().Header().Set("Retry-After", string(strconv.AppendInt(numBuf[:0], middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter), 10)))
				resCopy := result
				return cfg.ErrorHandler(c, &resCopy)
			}

			return next(c)
		}
	}
}

func defaultEchoErrorHandler(c labstackecho.Context, result *rateshield.Result) error {
	retryAfterSec := middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter)
	var bodyBuf [64]byte
	body := append(bodyBuf[:0], `{"error":"rate limit exceeded","retry_after":`...)
	body = strconv.AppendInt(body, retryAfterSec, 10)
	body = append(body, '}')
	return c.JSONBlob(http.StatusTooManyRequests, body)
}

// EchoSimple is a simplified Echo middleware that uses sensible defaults.
func EchoSimple(limiter rateshield.Limiter) labstackecho.MiddlewareFunc {
	return Echo(EchoConfig{
		Limiter: limiter,
	})
}

// EchoKeyByIP returns a spoof-resistant key extractor using direct RemoteAddr
// via rateshield.KeyByIP. Behind a reverse proxy, use rateshield.NewTrustedIPExtractor instead.
func EchoKeyByIP() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return rateshield.KeyByIP(c.Request())
	}
}

// EchoKeyByHeader returns a key extractor that uses a header value.
func EchoKeyByHeader(header string) func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.Request().Header.Get(header)
	}
}

// EchoKeyByPath returns a key extractor using the HTTP method and Echo's route template (c.Path()).
func EchoKeyByPath() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return c.Request().Method + ":" + c.Path()
	}
}

// EchoKeyByIPAndPath returns a key extractor combining direct RemoteAddr (via rateshield.KeyByIP),
// HTTP method, and Echo's route template (c.Path()). Behind a reverse proxy, configure
// rateshield.NewTrustedIPExtractor instead.
func EchoKeyByIPAndPath() func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		return rateshield.KeyByIP(c.Request()) + ":" + c.Request().Method + ":" + c.Path()
	}
}

// EchoKeyByUserID returns a key extractor using user ID from header, falling back to
// direct RemoteAddr (via rateshield.KeyByIP) when the header is absent.
func EchoKeyByUserID(header string) func(c labstackecho.Context) string {
	return func(c labstackecho.Context) string {
		userID := c.Request().Header.Get(header)
		if userID == "" {
			return rateshield.KeyByIP(c.Request())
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
