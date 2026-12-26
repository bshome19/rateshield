package rateshield

// Hooks receives lifecycle callbacks for rate limit evaluations and errors.
// Implementations must be safe for concurrent use and non-blocking on hot paths.
// Avoid placing raw client IP addresses or unbounded keys into metric labels to prevent
// high-cardinality time-series blowups.
type Hooks interface {
	// OnAllow is called when a request is permitted.
	OnAllow(key string, res Result)

	// OnDeny is called when a request is rejected by the rate limit.
	OnDeny(key string, res Result)

	// OnError is called when the underlying store returns an error, or with ErrInvalidConfig when a
	// PolicyResolver returns an unusable policy and the limiter's own limits are used instead.
	OnError(key string, err error)

	// OnFallback is called when a fallback store diverts traffic to its secondary backend.
	OnFallback(key string, err error)
}

// HookFuncs implements Hooks using optional callback functions.
// Nil function fields are safely ignored.
type HookFuncs struct {
	OnAllowFunc    func(key string, res Result)
	OnDenyFunc     func(key string, res Result)
	OnErrorFunc    func(key string, err error)
	OnFallbackFunc func(key string, err error)
}

// OnAllow invokes OnAllowFunc if set.
func (h HookFuncs) OnAllow(key string, res Result) {
	if h.OnAllowFunc != nil {
		h.OnAllowFunc(key, res)
	}
}

// OnDeny invokes OnDenyFunc if set.
func (h HookFuncs) OnDeny(key string, res Result) {
	if h.OnDenyFunc != nil {
		h.OnDenyFunc(key, res)
	}
}

// OnError invokes OnErrorFunc if set.
func (h HookFuncs) OnError(key string, err error) {
	if h.OnErrorFunc != nil {
		h.OnErrorFunc(key, err)
	}
}

// OnFallback invokes OnFallbackFunc if set.
func (h HookFuncs) OnFallback(key string, err error) {
	if h.OnFallbackFunc != nil {
		h.OnFallbackFunc(key, err)
	}
}
