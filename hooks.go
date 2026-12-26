package rateshield

import (
	"context"

	"github.com/bshome19/rateshield/store"
)

// Hooks holds optional callbacks for rate limit evaluations and errors. Nil callbacks are skipped.
// They run synchronously on every request with its context, so they must be safe for concurrent use
// and must not block. Avoid placing raw client IP addresses or unbounded keys into metric labels to
// prevent high-cardinality time-series blowups.
//
// To observe a store.FallbackStore switching to its secondary store, use store.FallbackConfig.
type Hooks struct {
	// OnAllow is called when a request is permitted.
	OnAllow func(ctx context.Context, key string, res Result)

	// OnDeny is called when a request is rejected by the rate limit.
	OnDeny func(ctx context.Context, key string, res Result)

	// OnError is called when the underlying store returns an error, or with ErrInvalidConfig when a
	// PolicyResolver returns an unusable policy and the limiter's own limits are used instead.
	OnError func(ctx context.Context, key string, err error)
}

func (h *Hooks) error(ctx context.Context, key string, err error) {
	if h.OnError != nil {
		h.OnError(ctx, key, err)
	}
}

// finish converts a store evaluation into a Result and reports the outcome. limit is the
// configured limit, which a store may override (e.g., with a scaled failover limit).
func (h *Hooks) finish(ctx context.Context, key string, limit int64, eval store.EvalResult, err error) (Result, error) {
	if err != nil {
		h.error(ctx, key, err)
		return Result{}, err
	}
	if eval.Limit > 0 {
		limit = eval.Limit
	}
	res := Result{
		Allowed:    eval.Allowed,
		Limit:      limit,
		Remaining:  eval.Remaining,
		ResetAt:    eval.ResetAt,
		RetryAfter: eval.RetryAfter,
	}
	report := h.OnAllow
	if !res.Allowed {
		report = h.OnDeny
	}
	if report != nil {
		report(ctx, key, res)
	}
	return res, nil
}
