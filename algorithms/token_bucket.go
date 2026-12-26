// Package algorithms repeats the limiters of the rateshield package.
//
// Deprecated: use the same names in github.com/bshome19/rateshield. This package will be removed in v1.0.0.
package algorithms

import (
	"github.com/bshome19/rateshield"
)

// TokenBucket implements the token bucket rate limiting algorithm.
//
// Deprecated: use rateshield.TokenBucket. It will be removed in v1.0.0.
type TokenBucket = rateshield.TokenBucket

// TokenBucketConfig holds the configuration for a TokenBucket limiter.
//
// Deprecated: use rateshield.TokenBucketConfig. It will be removed in v1.0.0.
type TokenBucketConfig = rateshield.TokenBucketConfig

// NewTokenBucket creates a new TokenBucket rate limiter.
//
// Deprecated: use rateshield.NewTokenBucket. It will be removed in v1.0.0.
func NewTokenBucket(cfg TokenBucketConfig) (*TokenBucket, error) {
	return rateshield.NewTokenBucket(cfg)
}
