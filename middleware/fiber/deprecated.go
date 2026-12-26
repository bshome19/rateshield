package fiber

import (
	"github.com/bshome19/rateshield"
	gofiber "github.com/gofiber/fiber/v2"
)

// FiberConfig holds the configuration for Fiber rate limiting middleware.
//
// Deprecated: use Config. It will be removed in v1.0.0.
type FiberConfig = Config

// Fiber returns a Fiber middleware for rate limiting.
//
// Deprecated: use New. It will be removed in v1.0.0.
func Fiber(cfg Config) gofiber.Handler {
	return New(cfg)
}

// FiberSimple is a simplified Fiber middleware that uses sensible defaults.
//
// Deprecated: use NewSimple. It will be removed in v1.0.0.
func FiberSimple(limiter rateshield.Limiter) gofiber.Handler {
	return NewSimple(limiter)
}

// FiberKeyByIPAndRoute returns a key extractor combining client IP, HTTP method and raw request path.
//
// Deprecated: use KeyByIPAndPath. It will be removed in v1.0.0.
func FiberKeyByIPAndRoute() func(c *gofiber.Ctx) string {
	return KeyByIPAndPath()
}

// FiberKeyByRoute returns a key extractor that uses the HTTP method and raw request path.
//
// Deprecated: use KeyByPath. It will be removed in v1.0.0.
func FiberKeyByRoute() func(c *gofiber.Ctx) string {
	return KeyByPath()
}

// FiberKeyByIP returns a key extractor that uses the client IP.
//
// Deprecated: use KeyByIP. It will be removed in v1.0.0.
func FiberKeyByIP() func(c *gofiber.Ctx) string {
	return KeyByIP()
}

// FiberKeyByHeader returns a key extractor that uses a header value.
//
// Deprecated: use KeyByHeader. It will be removed in v1.0.0.
func FiberKeyByHeader(header string) func(c *gofiber.Ctx) string {
	return KeyByHeader(header)
}

// FiberKeyByUserID returns a key extractor that uses a user ID from header.
//
// Deprecated: use KeyByUserID. It will be removed in v1.0.0.
func FiberKeyByUserID(header string) func(c *gofiber.Ctx) string {
	return KeyByUserID(header)
}
