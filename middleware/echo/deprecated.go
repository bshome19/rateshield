package echo

import (
	"github.com/bshome19/rateshield"
	labstackecho "github.com/labstack/echo/v4"
)

// EchoConfig holds the configuration for Echo rate limiting middleware.
//
// Deprecated: use Config. It will be removed in v1.0.0.
type EchoConfig = Config

// Echo returns an Echo middleware for rate limiting.
//
// Deprecated: use New. It will be removed in v1.0.0.
func Echo(cfg Config) labstackecho.MiddlewareFunc {
	return New(cfg)
}

// EchoSimple is a simplified Echo middleware that uses sensible defaults.
//
// Deprecated: use NewSimple. It will be removed in v1.0.0.
func EchoSimple(limiter rateshield.Limiter) labstackecho.MiddlewareFunc {
	return NewSimple(limiter)
}

// EchoKeyByIPAndPath returns a key extractor combining client IP, HTTP method and route template.
//
// Deprecated: use KeyByIPAndRoute. It will be removed in v1.0.0.
func EchoKeyByIPAndPath() func(c labstackecho.Context) string {
	return KeyByIPAndRoute()
}

// EchoKeyByPath returns a key extractor using the HTTP method and route template.
//
// Deprecated: use KeyByRoute. It will be removed in v1.0.0.
func EchoKeyByPath() func(c labstackecho.Context) string {
	return KeyByRoute()
}

// EchoKeyByIP returns a key extractor using the direct client IP.
//
// Deprecated: use KeyByIP. It will be removed in v1.0.0.
func EchoKeyByIP() func(c labstackecho.Context) string {
	return KeyByIP()
}

// EchoKeyByHeader returns a key extractor that uses a header value.
//
// Deprecated: use KeyByHeader. It will be removed in v1.0.0.
func EchoKeyByHeader(header string) func(c labstackecho.Context) string {
	return KeyByHeader(header)
}

// EchoKeyByUserID returns a key extractor using user ID from header.
//
// Deprecated: use KeyByUserID. It will be removed in v1.0.0.
func EchoKeyByUserID(header string) func(c labstackecho.Context) string {
	return KeyByUserID(header)
}

// EchoKeyByParam returns a key extractor using a URL parameter.
//
// Deprecated: use KeyByParam. It will be removed in v1.0.0.
func EchoKeyByParam(param string) func(c labstackecho.Context) string {
	return KeyByParam(param)
}
