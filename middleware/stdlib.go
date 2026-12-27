package middleware

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/bshome19/rateshield"
)

// Stdlib returns a middleware for the standard net/http library (also directly compatible with Chi).
// It panics for a nil Limiter, or a StoreErrorHandler without FailClosed.
func Stdlib(cfg Config) func(http.Handler) http.Handler {
	if cfg.Limiter == nil {
		panic("rateshield: rate limiting middleware requires a non-nil Limiter")
	}
	if cfg.StoreErrorHandler != nil && cfg.FailStrategy != rateshield.FailClosed {
		panic("rateshield: StoreErrorHandler is only used with FailStrategy: rateshield.FailClosed")
	}
	if cfg.KeyExtractor == nil {
		cfg.KeyExtractor = rateshield.KeyByIP
	}
	if cfg.DeniedHandler == nil {
		cfg.DeniedHandler = DefaultDeniedHandler
	}
	if cfg.StoreErrorHandler == nil {
		cfg.StoreErrorHandler = defaultStoreErrorHandler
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

			result, err := cfg.Limiter.Allow(r.Context(), key)
			if err != nil {
				if cfg.FailStrategy == rateshield.FailClosed {
					cfg.StoreErrorHandler(w, r, err)
					return
				}
				if ctxErr := r.Context().Err(); ctxErr != nil {
					w.WriteHeader(doneStatus(ctxErr))
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			SetRateLimitHeaders(w, result)

			if !result.Allowed {
				var numBuf [20]byte
				w.Header().Set("Retry-After", string(strconv.AppendInt(numBuf[:0], FormatDeniedRetryAfterSeconds(result.RetryAfter), 10)))
				cfg.DeniedHandler(w, r, result)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// doneStatus is the response to a request that was not checked because its context ended first. Letting
// it through would allow clients to avoid the limit by disconnecting early.
func doneStatus(ctxErr error) int {
	if errors.Is(ctxErr, context.Canceled) {
		return 499 // client closed request, as logged by Nginx; the client never sees it
	}
	return http.StatusServiceUnavailable
}

// StdlibSimple is a simplified middleware that uses sensible defaults.
func StdlibSimple(limiter rateshield.Limiter) func(http.Handler) http.Handler {
	return Stdlib(Config{
		Limiter: limiter,
	})
}
