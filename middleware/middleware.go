// Package middleware provides core stdlib HTTP rate-limiting middleware and shared header helpers.
package middleware

import (
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/bshome19/rateshield"
)

// Config holds the configuration for rate limiting middleware.
type Config struct {
	// Limiter is the rate limiter instance.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to KeyByIP if not provided.
	KeyExtractor rateshield.KeyExtractor

	// ErrorHandler is called when rate limit is exceeded.
	// Defaults to a JSON error response if not provided.
	ErrorHandler func(w http.ResponseWriter, r *http.Request, result *rateshield.Result)

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	FailStrategy rateshield.FailStrategy

	// Skip is a function to determine if rate limiting should be skipped.
	Skip func(r *http.Request) bool
}

// FormatRetryAfterSeconds converts a sub-second or multi-second RetryAfter duration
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

// SetRateLimitHeaders sets both legacy X-RateLimit-* and modern IETF RateLimit-* headers.
func SetRateLimitHeaders(w http.ResponseWriter, result *rateshield.Result) {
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

func setRateLimitHeaders(w http.ResponseWriter, result *rateshield.Result) {
	SetRateLimitHeaders(w, result)
}

// DefaultErrorHandler writes a standard 429 JSON error response with Retry-After header.
func DefaultErrorHandler(w http.ResponseWriter, r *http.Request, result *rateshield.Result) {
	retryAfterSec := FormatRetryAfterSeconds(result.RetryAfter)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", strconv.FormatInt(retryAfterSec, 10))
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"error":"rate limit exceeded","retry_after":` +
		strconv.FormatInt(retryAfterSec, 10) + `}`))
}

func defaultErrorHandler(w http.ResponseWriter, r *http.Request, result *rateshield.Result) {
	DefaultErrorHandler(w, r, result)
}
