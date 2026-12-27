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

// Config holds the configuration for Fiber rate limiting middleware.
type Config struct {
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to c.IP(), with IPv6 addresses grouped by /64. If it returns an empty string, that
	// default is used instead. Use Skip to exempt requests.
	// c.IP() is the address that opened the connection unless ProxyHeader is set in fiber.Config.
	// Behind a reverse proxy, set ProxyHeader to a header the proxy always overwrites, such as
	// X-Real-IP, together with EnableTrustedProxyCheck and TrustedProxies. Avoid X-Forwarded-For:
	// most proxies append to it, so clients could evade limits by sending their own value.
	KeyExtractor func(c *gofiber.Ctx) string

	// DeniedHandler responds to requests over the limit. The rate limit and Retry-After headers
	// are already set. Defaults to a JSON 429 response.
	DeniedHandler func(c *gofiber.Ctx, result rateshield.Result) error

	// StoreErrorHandler responds to requests blocked because the limiter's store failed. It requires
	// FailStrategy: FailClosed, since FailOpen lets those requests through; creating the middleware
	// panics otherwise. Defaults to a 503 response. To observe store errors, use rateshield.Hooks.
	StoreErrorHandler func(c *gofiber.Ctx, err error) error

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	// With a store.FallbackStore, FailClosed only takes effect on the store from its PrimaryOnly method.
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(c *gofiber.Ctx) bool
}

// New returns a Fiber middleware for rate limiting.
// It panics for a nil Limiter, or a StoreErrorHandler without FailClosed.
func New(cfg Config) gofiber.Handler {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.StoreErrorHandler != nil && cfg.FailStrategy != rateshield.FailClosed {
		panic("rateshield: StoreErrorHandler is only used with FailStrategy: rateshield.FailClosed")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = clientIP
	}
	if cfg.DeniedHandler == nil {
		cfg.DeniedHandler = defaultDeniedHandler
	}
	if cfg.StoreErrorHandler == nil {
		cfg.StoreErrorHandler = defaultStoreErrorHandler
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
		result, err := cfg.Limiter.Allow(c.UserContext(), strings.Clone(key))
		if err != nil {
			if cfg.FailStrategy == rateshield.FailClosed {
				return cfg.StoreErrorHandler(c, err)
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
			return cfg.DeniedHandler(c, result)
		}

		return c.Next()
	}
}

// clientIP groups IPv6 clients by /64, like rateshield.KeyByIP.
func clientIP(c *gofiber.Ctx) string {
	return rateshield.MaskIPv6(c.IP(), 64)
}

func defaultStoreErrorHandler(c *gofiber.Ctx, _ error) error {
	return c.Status(gofiber.StatusServiceUnavailable).SendString("rate limit store error")
}

func defaultDeniedHandler(c *gofiber.Ctx, result rateshield.Result) error {
	return c.Status(gofiber.StatusTooManyRequests).JSON(gofiber.Map{
		"error":       "rate limit exceeded",
		"retry_after": middleware.FormatDeniedRetryAfterSeconds(result.RetryAfter),
	})
}

// NewSimple is a simplified Fiber middleware that uses sensible defaults.
func NewSimple(limiter rateshield.Limiter) gofiber.Handler {
	return New(Config{
		Limiter: limiter,
	})
}

// KeyByIP returns a key extractor that uses the client IP, with IPv6 addresses grouped by /64.
func KeyByIP() func(c *gofiber.Ctx) string {
	return clientIP
}

// KeyByHeader returns a key extractor that uses a header value.
func KeyByHeader(header string) func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		return c.Get(header)
	}
}

// KeyByPath returns a key extractor that uses the HTTP method and raw request path (c.Path()).
// For parameterized routes with high ID cardinality, prefer c.Route().Path instead.
func KeyByPath() func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		return c.Method() + ":" + c.Path()
	}
}

// KeyByIPAndPath returns a key extractor combining client IP, HTTP method, and raw request path (c.Path()).
// For parameterized routes with high ID cardinality, prefer c.Route().Path instead.
func KeyByIPAndPath() func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		return clientIP(c) + ":" + c.Method() + ":" + c.Path()
	}
}

// KeyByUserID returns a key extractor that uses a user ID from header.
func KeyByUserID(header string) func(c *gofiber.Ctx) string {
	return func(c *gofiber.Ctx) string {
		userID := c.Get(header)
		if userID == "" {
			return clientIP(c)
		}
		return "user:" + userID
	}
}
