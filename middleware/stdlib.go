package middleware

import (
	"net/http"
	"strconv"

	"github.com/bshome19/rateshield"
)

// Stdlib returns a middleware for the standard net/http library (also directly compatible with Chi).
// It panics if cfg.Limiter is nil.
func Stdlib(cfg Config) func(http.Handler) http.Handler {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = rateshield.KeyByIP
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = DefaultErrorHandler
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.Skip != nil && cfg.Skip(r) {
				next.ServeHTTP(w, r)
				return
			}

			key := cfg.KeyExtractor(r)
			if key == "" {
				key = rateshield.KeyByIP(r)
			}

			result, err := AllowRequest(r.Context(), cfg.Limiter, key)
			if err != nil {
				if cfg.FailStrategy == rateshield.FailClosed {
					http.Error(w, "rate limit store error", http.StatusInternalServerError)
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			SetRateLimitHeadersValue(w, result)

			if !result.Allowed {
				var numBuf [20]byte
				w.Header().Set("Retry-After", string(strconv.AppendInt(numBuf[:0], FormatDeniedRetryAfterSeconds(result.RetryAfter), 10)))
				resCopy := result
				cfg.ErrorHandler(w, r, &resCopy)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// StdlibSimple is a simplified middleware that uses sensible defaults.
func StdlibSimple(limiter rateshield.Limiter) func(http.Handler) http.Handler {
	return Stdlib(Config{
		Limiter: limiter,
	})
}
