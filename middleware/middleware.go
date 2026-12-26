// Package middleware provides core stdlib HTTP rate-limiting middleware and shared header helpers.
package middleware

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/bshome19/rateshield"
)

// AllowRequest calls FastLimiter.AllowFast when supported to avoid allocating *Result,
// falling back to Limiter.Allow otherwise.
func AllowRequest(ctx context.Context, limiter rateshield.Limiter, key string) (rateshield.Result, error) {
	if fl, ok := limiter.(rateshield.FastLimiter); ok {
		return fl.AllowFast(ctx, key)
	}
	res, err := limiter.Allow(ctx, key)
	if err != nil || res == nil {
		return rateshield.Result{}, err
	}
	return *res, nil
}

// Config holds the configuration for rate limiting middleware.
type Config struct {
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to KeyByIP (direct RemoteAddr) if not provided.
	// If it returns an empty string, the client IP is used instead. Use Skip to exempt requests.
	// Prefer bounded route templates over raw URL paths with IDs to avoid key-cardinality blowups.
	KeyExtractor rateshield.KeyExtractor

	// ErrorHandler is called when rate limit is exceeded.
	// Defaults to a JSON error response if not provided.
	ErrorHandler func(w http.ResponseWriter, r *http.Request, result *rateshield.Result)

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	// FailOpen prioritizes general availability; auth, login, OTP, and payment endpoints
	// should explicitly configure FailClosed.
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(r *http.Request) bool
}

// FormatRetryAfterSeconds converts a sub-second or multi-second duration
// into RFC-compliant whole seconds rounded up (returns 0 when d <= 0).
func FormatRetryAfterSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	secs := int64(math.Ceil(d.Seconds()))
	if secs < 1 {
		return 1
	}
	return secs
}

// FormatDeniedRetryAfterSeconds formats Retry-After for HTTP 429 responses,
// clamping values <= 0 to 1 second to prevent immediate client retry bursts.
func FormatDeniedRetryAfterSeconds(d time.Duration) int64 {
	secs := FormatRetryAfterSeconds(d)
	if secs < 1 {
		return 1
	}
	return secs
}

// SetRateLimitHeaders sets both legacy X-RateLimit-* and modern IETF RateLimit-* headers.
func SetRateLimitHeaders(w http.ResponseWriter, result *rateshield.Result) {
	if result == nil {
		return
	}
	SetRateLimitHeadersValue(w, *result)
}

// SetRateLimitHeadersValue sets rate-limit headers from a Result value without requiring a heap pointer.
func SetRateLimitHeadersValue(w http.ResponseWriter, result rateshield.Result) {
	limitStr := strconv.FormatInt(result.Limit, 10)
	remainingStr := strconv.FormatInt(result.Remaining, 10)
	resetUnix := strconv.FormatInt(result.ResetAt.Unix(), 10)

	// Standard legacy headers
	w.Header().Set("X-RateLimit-Limit", limitStr)
	w.Header().Set("X-RateLimit-Remaining", remainingStr)
	w.Header().Set("X-RateLimit-Reset", resetUnix)

	// Modern IETF Draft headers
	w.Header().Set("RateLimit-Limit", limitStr)
	w.Header().Set("RateLimit-Remaining", remainingStr)

	resetDelta := FormatRetryAfterSeconds(time.Until(result.ResetAt))
	w.Header().Set("RateLimit-Reset", strconv.FormatInt(resetDelta, 10))
}

// DefaultErrorHandler writes a standard 429 JSON error response with Retry-After header.
// When result is nil, Retry-After defaults to 1 second and HTTP 429 is still emitted.
func DefaultErrorHandler(w http.ResponseWriter, r *http.Request, result *rateshield.Result) {
	retryAfterSec := int64(1)
	if result != nil {
		retryAfterSec = FormatDeniedRetryAfterSeconds(result.RetryAfter)
	}
	var numBuf [20]byte
	retryStr := string(strconv.AppendInt(numBuf[:0], retryAfterSec, 10))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", retryStr)
	w.WriteHeader(http.StatusTooManyRequests)

	var bodyBuf [64]byte
	body := append(bodyBuf[:0], `{"error":"rate limit exceeded","retry_after":`...)
	body = strconv.AppendInt(body, retryAfterSec, 10)
	body = append(body, '}')
	_, _ = w.Write(body) //nolint:gosec // G705 false positive: body is constant text and an integer
}
