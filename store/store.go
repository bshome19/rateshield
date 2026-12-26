// Package store provides storage backends for rateshield rate limiters.
package store

import (
	"context"
	"errors"
	"time"
)

// ErrInvalidCost is returned when a request's Cost is less than 1. rateshield.ErrInvalidCost is the same error.
var ErrInvalidCost = errors.New("invalid rate limit request cost")

// TokenBucketRequest describes a token bucket evaluation.
type TokenBucketRequest struct {
	// Key identifies the bucket.
	Key string

	// Rate is the number of tokens added per second.
	Rate float64

	// Capacity is the maximum number of tokens (burst size).
	Capacity int64

	// Cost is the number of tokens to take. It must be at least 1.
	Cost int64

	// TTL is how long to keep the bucket after its last allowed request. Limiters pass at least the
	// time a drained bucket needs to refill; anything shorter lets clients regain a full burst early.
	TTL time.Duration
}

// WindowRequest describes a fixed window, sliding window counter or sliding window log evaluation.
type WindowRequest struct {
	// Key identifies the window's owner.
	Key string

	// Limit is the maximum total cost allowed per window.
	Limit int64

	// Window is the window duration.
	Window time.Duration

	// Cost is the amount of Limit to use. It must be at least 1.
	Cost int64

	// TTL is how long to keep state. Stores raise it when it is too short for the algorithm to be correct.
	TTL time.Duration
}

// EvalResult represents the outcome of an atomic rate limit store evaluation.
type EvalResult struct {
	Allowed    bool
	Limit      int64 // Optional effective limit enforced by the store (e.g., scaled failover limit); 0 uses caller's configured limit.
	Remaining  int64
	ResetAt    time.Time
	RetryAfter time.Duration
}

// Store is the interface for rate limit state storage. Implementations must evaluate each request
// atomically and be safe for concurrent use. They should reject a Cost below 1 with ErrInvalidCost.
type Store interface {
	// Reset removes the state for a key.
	Reset(ctx context.Context, key string) error

	// AllowTokenBucket performs an atomic token bucket evaluation.
	AllowTokenBucket(ctx context.Context, req TokenBucketRequest) (EvalResult, error)

	// AllowFixedWindow performs an atomic fixed window evaluation.
	AllowFixedWindow(ctx context.Context, req WindowRequest) (EvalResult, error)

	// AllowSlidingWindowCounter performs an atomic sliding window counter evaluation.
	AllowSlidingWindowCounter(ctx context.Context, req WindowRequest) (EvalResult, error)

	// AllowSlidingWindowLog performs an atomic sliding window log evaluation.
	AllowSlidingWindowLog(ctx context.Context, req WindowRequest) (EvalResult, error)

	// Close releases any resources associated with the store.
	Close() error
}
