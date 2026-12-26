package chi

import (
	"net/http"

	"github.com/bshome19/rateshield"
)

// ChiConfig holds the configuration for Chi rate limiting middleware.
//
// Deprecated: use Config. It will be removed in v1.0.0.
type ChiConfig = Config

// Chi returns a Chi-compatible middleware for rate limiting.
//
// Deprecated: use New. It will be removed in v1.0.0.
func Chi(cfg Config) func(http.Handler) http.Handler {
	return New(cfg)
}

// ChiSimple is a simplified Chi middleware that uses sensible defaults.
//
// Deprecated: use NewSimple. It will be removed in v1.0.0.
func ChiSimple(limiter rateshield.Limiter) func(http.Handler) http.Handler {
	return NewSimple(limiter)
}

// ChiKeyByURLParam returns a key extractor that uses a Chi URL route parameter.
//
// Deprecated: use KeyByURLParam. It will be removed in v1.0.0.
func ChiKeyByURLParam(param string) rateshield.KeyExtractor {
	return KeyByURLParam(param)
}

// ChiRateLimit is an alternative to New that takes functional options.
//
// Deprecated: use New. It will be removed in v1.0.0.
func ChiRateLimit(limiter rateshield.Limiter, opts ...ChiOption) func(http.Handler) http.Handler {
	cfg := Config{Limiter: limiter}
	for _, opt := range opts {
		opt(&cfg)
	}
	return New(cfg)
}

// ChiOption configures ChiRateLimit.
//
// Deprecated: use Config with New. It will be removed in v1.0.0.
type ChiOption func(*Config)

// WithChiKeyExtractor sets Config.KeyExtractor.
//
// Deprecated: use Config.KeyExtractor with New. It will be removed in v1.0.0.
func WithChiKeyExtractor(ke rateshield.KeyExtractor) ChiOption {
	return func(cfg *Config) {
		cfg.KeyExtractor = ke
	}
}

// WithChiErrorHandler sets Config.DeniedHandler.
//
// Deprecated: use Config.DeniedHandler with New. It will be removed in v1.0.0.
func WithChiErrorHandler(eh func(w http.ResponseWriter, r *http.Request, result *rateshield.Result)) ChiOption {
	return func(cfg *Config) {
		cfg.DeniedHandler = nil
		if eh != nil {
			cfg.DeniedHandler = func(w http.ResponseWriter, r *http.Request, result rateshield.Result) {
				eh(w, r, &result)
			}
		}
	}
}

// WithChiSkip sets Config.Skip.
//
// Deprecated: use Config.Skip with New. It will be removed in v1.0.0.
func WithChiSkip(skip func(r *http.Request) bool) ChiOption {
	return func(cfg *Config) {
		cfg.Skip = skip
	}
}

// WithChiFailStrategy sets Config.FailStrategy.
//
// Deprecated: use Config.FailStrategy with New. It will be removed in v1.0.0.
func WithChiFailStrategy(strategy rateshield.FailStrategy) ChiOption {
	return func(cfg *Config) {
		cfg.FailStrategy = strategy
	}
}
