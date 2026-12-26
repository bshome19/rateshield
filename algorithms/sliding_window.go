package algorithms

import (
	"github.com/bshome19/rateshield"
)

// SlidingWindow implements the sliding window log rate limiting algorithm.
//
// Deprecated: use rateshield.SlidingWindowLog. It will be removed in v1.0.0.
type SlidingWindow = rateshield.SlidingWindowLog

// SlidingWindowConfig holds the configuration for a SlidingWindow limiter.
//
// Deprecated: use rateshield.SlidingWindowLogConfig. It will be removed in v1.0.0.
type SlidingWindowConfig = rateshield.SlidingWindowLogConfig

// NewSlidingWindow creates a new SlidingWindow rate limiter.
//
// Deprecated: use rateshield.NewSlidingWindowLog. It will be removed in v1.0.0.
func NewSlidingWindow(cfg SlidingWindowConfig) (*SlidingWindow, error) {
	return rateshield.NewSlidingWindowLog(cfg)
}
