// Package fiber provides Fiber rate-limiting middleware backed by RateShield.
package fiber

import (
	"strconv"
	"strings"
	"time"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	gofiber "github.com/gofiber/fiber/v2"
)

// FiberConfig holds the configuration for Fiber rate limiting middleware.
type FiberConfig struct {
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to c.IP(), with IPv6 addresses grouped by /64. If it returns an empty string, that
	// default is used instead. Use Skip to exempt requests.
	// In Fiber, c.IP() reads RemoteAddr unless ProxyHeader is set; if you enable ProxyHeader
	// behind a reverse proxy, also set EnableTrustedProxyCheck and TrustedProxies in fiber.Config
	// to prevent header spoofing.
	KeyExtractor func(c *gofiber.Ctx) string

	// ErrorHandler is called when rate limit is exceeded.
	ErrorHandler func(c *gofiber.Ctx, result *rateshield.Result) error

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(c *gofiber.Ctx) bool
}

// Fiber returns a Fiber middleware for rate limiting. It panics if cfg.Limiter is nil.
func Fiber(cfg FiberConfig) gofiber.Handler {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = clientIP
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = defaultFiberErrorHandler
	}

	return func(c *gofiber.Ctx) error {
		if cfg.Skip != nil && cfg.Skip(c) {
			return c.Next()
		}

		key := cfg.KeyExtractor(c)
		if key == "" {
			key = clientIP(c)
		}

		// Fiber reuses the memory behind strings such as c.Get(), but stores and hooks may keep the key.
		result, err := middleware.AllowRequest(c.UserContext(), cfg.Limiter, strings.Clone(key))
		if err != nil {
			if cfg.FailStrategy == rateshield.FailClosed {
				return c.Status(gofiber.StatusInternalServerError).SendString("rate limit store error")
			}
			return c.Next()
		}

		limitStr := strconv.FormatInt(result.Limit, 10)
		remainingStr := strconv.FormatInt(result.Remaining, 10)
		c.Set("X-RateLimit-Limit", limitStr)
		c.Set("X-RateLimit-Remaining", remainingStr)
		c.Set("X-RateLimit-Reset", strconv.FormatInt(result.ResetAt.Unix(), 10))
		c.Set("RateLimit-Limit", limitStr)
		c.Set("RateLimit-Remaining", remainingStr)
		c.Set("RateLimit-Reset", strconv.FormatInt(middleware.FormatRetryAfterSeconds(time.Until(result.ResetAt)), 10))

		if !result.Allowed {
			c.Set("Retry-After", strconv.FormatInt(middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter), 10))
			resCopy := result
			return cfg.ErrorHandler(c, &resCopy)
		}

		return c.Next()
	}
}

// clientIP groups IPv6 clients by /64, like rateshield.KeyByIP.
func clientIP(c *gofiber.Ctx) string {
	return rateshield.MaskIPv6(c.IP(), 64)
}

func defaultFiberErrorHandler(c *gofiber.Ctx, result *rateshield.Result) error {
	return c.Status(gofiber.StatusTooManyRequests).JSON(gofiber.Map{
		"error":       "rate limit exceeded",
		"retry_after": middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter),
	})
}

// FiberSimple is a simplified Fiber middleware that uses sensible defaults.
func FiberSimple(limiter rateshield.Limiter) gofiber.Handler {
	return Fiber(FiberConfig{
		Limiter: limiter,
	})
}

// FiberKeyByIP returns a key extractor that uses the client IP, with IPv6 addresses grouped by /64.
func FiberKeyByIP() func(c *gofiber.Ctx) string {
	return clientIP
}

// FiberKeyByHeader returns a key extractor that uses a header value.
func FiberKeyByHeader(header string) func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		return c.Get(header)
	}
}

// FiberKeyByRoute returns a key extractor that uses the HTTP method and raw request path (c.Path()).
// For parameterized routes with high ID cardinality, prefer c.Route().Path instead.
func FiberKeyByRoute() func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		return c.Method() + ":" + c.Path()
	}
}

// FiberKeyByIPAndRoute returns a key extractor combining client IP, HTTP method, and raw request path (c.Path()).
// For parameterized routes with high ID cardinality, prefer c.Route().Path instead.
func FiberKeyByIPAndRoute() func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		return clientIP(c) + ":" + c.Method() + ":" + c.Path()
	}
}

// FiberKeyByUserID returns a key extractor that uses a user ID from header.
func FiberKeyByUserID(header string) func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		userID := c.Get(header)
		if userID == "" {
			return clientIP(c)
		}
		return "user:" + userID
	}
}
