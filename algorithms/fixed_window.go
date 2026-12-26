package algorithms

import (
	"github.com/bshome19/rateshield"
)

// FixedWindow implements the fixed window counter rate limiting algorithm.
//
// Deprecated: use rateshield.FixedWindow. It will be removed in v1.0.0.
type FixedWindow = rateshield.FixedWindow

// FixedWindowConfig holds the configuration for a FixedWindow limiter.
//
// Deprecated: use rateshield.FixedWindowConfig. It will be removed in v1.0.0.
type FixedWindowConfig = rateshield.FixedWindowConfig

// NewFixedWindow creates a new FixedWindow rate limiter.
//
// Deprecated: use rateshield.NewFixedWindow. It will be removed in v1.0.0.
func NewFixedWindow(cfg FixedWindowConfig) (*FixedWindow, error) {
	return rateshield.NewFixedWindow(cfg)
}
