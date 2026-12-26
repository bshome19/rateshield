package rateshield

import "net/http"

// SlidingWindowAlgorithm uses the sliding window log algorithm.
//
// Deprecated: use SlidingWindowLogAlgorithm. It will be removed in v1.0.0.
const SlidingWindowAlgorithm = SlidingWindowLogAlgorithm

// SlidingWindow implements the sliding window log algorithm.
//
// Deprecated: use SlidingWindowLog. It will be removed in v1.0.0.
type SlidingWindow = SlidingWindowLog

// SlidingWindowConfig holds the configuration for a SlidingWindowLog limiter.
//
// Deprecated: use SlidingWindowLogConfig. It will be removed in v1.0.0.
type SlidingWindowConfig = SlidingWindowLogConfig

// NewSlidingWindow creates a new SlidingWindowLog rate limiter.
//
// Deprecated: use NewSlidingWindowLog. It will be removed in v1.0.0.
func NewSlidingWindow(cfg SlidingWindowLogConfig) (*SlidingWindowLog, error) {
	return NewSlidingWindowLog(cfg)
}

// KeyByRealIP extracts the exact direct client TCP IP address. Despite its name, it never read X-Real-IP.
//
// Deprecated: use KeyByExactIP. It will be removed in v1.0.0.
func KeyByRealIP(r *http.Request) string {
	return KeyByExactIP(r)
}
