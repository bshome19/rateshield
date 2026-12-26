package gin

import (
	"github.com/bshome19/rateshield"
	gingonic "github.com/gin-gonic/gin"
)

// GinConfig holds the configuration for Gin rate limiting middleware.
//
// Deprecated: use Config. It will be removed in v1.0.0.
type GinConfig = Config

// Gin returns a Gin middleware for rate limiting.
//
// Deprecated: use New. It will be removed in v1.0.0.
func Gin(cfg Config) gingonic.HandlerFunc {
	return New(cfg)
}

// GinSimple is a simplified Gin middleware that uses sensible defaults.
//
// Deprecated: use NewSimple. It will be removed in v1.0.0.
func GinSimple(limiter rateshield.Limiter) gingonic.HandlerFunc {
	return NewSimple(limiter)
}
