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
	// Limiter is the rate limiter instance. Required: a nil Limiter panics when the middleware is created.
	Limiter rateshield.Limiter

	// KeyExtractor extracts the rate limit key from the request.
	// Defaults to KeyByIP (direct RemoteAddr) if not provided.
	// If it returns an empty string, the client IP is used instead. Use Skip to exempt requests.
	// Prefer bounded route templates over raw URL paths with IDs to avoid key-cardinality blowups.
	KeyExtractor rateshield.KeyExtractor

	// DeniedHandler responds to requests over the limit. The rate limit and Retry-After headers
	// are already set. Defaults to DefaultDeniedHandler.
	DeniedHandler func(w http.ResponseWriter, r *http.Request, result rateshield.Result)

	// StoreErrorHandler responds to requests blocked because the limiter's store failed. It requires
	// FailStrategy: FailClosed, since FailOpen lets those requests through; creating the middleware
	// panics otherwise. Defaults to a 503 response. To observe store errors, use rateshield.Hooks.
	StoreErrorHandler func(w http.ResponseWriter, r *http.Request, err error)

	// FailStrategy determines behavior when limiter store fails (default: FailOpen).
	// Requests whose context has ended, such as those from clients that disconnected, are never let
	// through. FailOpen prioritizes general availability; auth, login, OTP, and payment endpoints
	// should explicitly configure FailClosed. With a store.FallbackStore, FailClosed only takes
	// effect on the store from its PrimaryOnly method.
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
	return int64(math.Ceil(d.Seconds()))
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

// SetRateLimitHeaders sets the X-RateLimit-Limit, -Remaining and -Reset headers and their RateLimit-*
// equivalents. X-RateLimit-Reset is a Unix time, and RateLimit-Reset is the number of seconds left.
//
// The RateLimit-* names come from an early draft of the IETF RateLimit header specification. Later
// drafts replaced them with RateLimit and RateLimit-Policy, which are not sent because their format
// is still changing.
func SetRateLimitHeaders(w http.ResponseWriter, result rateshield.Result) {
	limitStr := strconv.FormatInt(result.Limit, 10)
	remainingStr := strconv.FormatInt(result.Remaining, 10)
	resetUnix := strconv.FormatInt(result.ResetAt.Unix(), 10)

	w.Header().Set("X-RateLimit-Limit", limitStr)
	w.Header().Set("X-RateLimit-Remaining", remainingStr)
	w.Header().Set("X-RateLimit-Reset", resetUnix)

	w.Header().Set("RateLimit-Limit", limitStr)
	w.Header().Set("RateLimit-Remaining", remainingStr)

	resetDelta := FormatRetryAfterSeconds(time.Until(result.ResetAt))
	w.Header().Set("RateLimit-Reset", strconv.FormatInt(resetDelta, 10))
}

// SetRateLimitHeadersValue is the old name of SetRateLimitHeaders.
//
// Deprecated: use SetRateLimitHeaders. It will be removed in v1.0.0.
func SetRateLimitHeadersValue(w http.ResponseWriter, result rateshield.Result) {
	SetRateLimitHeaders(w, result)
}

// DefaultDeniedHandler writes a standard 429 JSON error response with a Retry-After header.
func DefaultDeniedHandler(w http.ResponseWriter, r *http.Request, result rateshield.Result) {
	retryAfterSec := FormatDeniedRetryAfterSeconds(result.RetryAfter)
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

// DefaultErrorHandler writes the same response as DefaultDeniedHandler. A nil result means Retry-After: 1.
//
// Deprecated: use DefaultDeniedHandler. It will be removed in v1.0.0.
func DefaultErrorHandler(w http.ResponseWriter, r *http.Request, result *rateshield.Result) {
	if result == nil {
		result = &rateshield.Result{}
	}
	DefaultDeniedHandler(w, r, *result)
}

func defaultStoreErrorHandler(w http.ResponseWriter, _ *http.Request, _ error) {
	http.Error(w, "rate limit store error", http.StatusServiceUnavailable)
}
