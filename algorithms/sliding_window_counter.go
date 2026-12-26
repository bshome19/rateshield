package algorithms

import (
	"github.com/bshome19/rateshield"
)

// SlidingWindowCounter implements the sliding window counter rate limiting algorithm.
//
// Deprecated: use rateshield.SlidingWindowCounter. It will be removed in v1.0.0.
type SlidingWindowCounter = rateshield.SlidingWindowCounter

// SlidingWindowCounterConfig holds the configuration for a SlidingWindowCounter limiter.
//
// Deprecated: use rateshield.SlidingWindowCounterConfig. It will be removed in v1.0.0.
type SlidingWindowCounterConfig = rateshield.SlidingWindowCounterConfig

// NewSlidingWindowCounter creates a new SlidingWindowCounter rate limiter.
//
// Deprecated: use rateshield.NewSlidingWindowCounter. It will be removed in v1.0.0.
func NewSlidingWindowCounter(cfg SlidingWindowCounterConfig) (*SlidingWindowCounter, error) {
	return rateshield.NewSlidingWindowCounter(cfg)
}
