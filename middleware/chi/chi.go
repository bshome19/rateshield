// Package chi provides Chi router rate-limiting middleware backed by RateShield.
package chi

import (
	"net/http"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
	chiv5 "github.com/go-chi/chi/v5"
)

// ChiConfig holds the configuration for Chi rate limiting middleware.
type ChiConfig = middleware.Config

// Chi returns a Chi-compatible middleware for rate limiting.
func Chi(cfg ChiConfig) func(http.Handler) http.Handler {
	return middleware.Stdlib(cfg)
}

// ChiSimple is a simplified Chi middleware that uses sensible defaults.
func ChiSimple(limiter rateshield.Limiter) func(http.Handler) http.Handler {
	return Chi(ChiConfig{
		Limiter: limiter,
	})
}

// ChiKeyByURLParam returns a key extractor that uses a Chi URL route parameter.
func ChiKeyByURLParam(param string) rateshield.KeyExtractor {
	return func(r *http.Request) string {
		val := chiv5.URLParam(r, param)
		if val == "" {
			return r.URL.Query().Get(param)
		}
		return val
	}
}

// ChiRateLimit is an alternative constructor that follows Chi's functional options conventions.
func ChiRateLimit(limiter rateshield.Limiter, opts ...ChiOption) func(http.Handler) http.Handler {
	cfg := ChiConfig{
		Limiter: limiter,
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	return Chi(cfg)
}

// ChiOption configures ChiConfig.
type ChiOption func(*ChiConfig)

// WithChiKeyExtractor sets a custom key extractor.
func WithChiKeyExtractor(ke rateshield.KeyExtractor) ChiOption {
	return func(cfg *ChiConfig) {
		cfg.KeyExtractor = ke
	}
}

// WithChiErrorHandler sets a custom error handler.
func WithChiErrorHandler(eh func(w http.ResponseWriter, r *http.Request, result *rateshield.Result)) ChiOption {
	return func(cfg *ChiConfig) {
		cfg.ErrorHandler = eh
	}
}

// WithChiSkip sets a skip function.
func WithChiSkip(skip func(r *http.Request) bool) ChiOption {
	return func(cfg *ChiConfig) {
		cfg.Skip = skip
	}
}
