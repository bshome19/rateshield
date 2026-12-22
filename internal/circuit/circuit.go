// Package circuit provides an atomic, low-overhead circuit breaker for storage failover.
package circuit

import (
	"sync"
	"sync/atomic"
	"time"
)

// State represents the circuit breaker state.
type State int32

const (
	// StateClosed allows traffic to the primary store (normal operation).
	StateClosed State = iota

	// StateOpen diverts traffic away from the primary store immediately (failing).
	StateOpen

	// StateHalfOpen allows a limited probe to test if the primary store has recovered.
	StateHalfOpen
)

// String returns the human-readable circuit breaker state name.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "CLOSED"
	case StateOpen:
		return "OPEN"
	case StateHalfOpen:
		return "HALF_OPEN"
	default:
		return "UNKNOWN"
	}
}

// Breaker implements a fast, lock-free on the closed hot-path circuit breaker.
type Breaker struct {
	state            int32 // State atomic
	halfOpenInFlight int32 // guard ensuring single in-flight probe in StateHalfOpen (protected by mu)
	failureCount     int64
	successCount     int64
	openUntil        int64  // monotonic nanoseconds since startTime
	generation       uint64 // monotonic epoch guarding against stale cross-cycle ABA races

	startTime        time.Time
	failureThreshold int64
	successThreshold int64
	cooldown         time.Duration

	mu sync.Mutex
}

// Config defines options for creating a Breaker.
type Config struct {
	// FailureThreshold is the number of consecutive errors to trip the circuit (default: 5).
	FailureThreshold int64

	// SuccessThreshold is the number of consecutive successes to close the circuit (default: 2).
	SuccessThreshold int64

	// Cooldown is the duration to remain open before probing in half-open state (default: 5s).
	Cooldown time.Duration
}

// New creates a new Breaker with the specified configuration.
func New(cfg Config) *Breaker {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 5
	}
	if cfg.SuccessThreshold <= 0 {
		cfg.SuccessThreshold = 2
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 5 * time.Second
	}

	return &Breaker{
		startTime:        time.Now(),
		failureThreshold: cfg.FailureThreshold,
		successThreshold: cfg.SuccessThreshold,
		cooldown:         cfg.Cooldown,
	}
}

func (b *Breaker) monotonicNow() int64 {
	return int64(time.Since(b.startTime))
}

// Allow returns true if the primary store should be attempted.
// In StateHalfOpen, at most one concurrent probe is permitted at a time to avoid a thundering herd.
func (b *Breaker) Allow() bool {
	allowed, _ := b.AllowWithGeneration()
	return allowed
}

// AllowWithGeneration returns (true, gen) if the primary store should be attempted.
// Callers should pass gen to ReportSuccessGen, ReportFailureGen, or ReleaseProbeGen so
// delayed completions from an earlier half-open cycle cannot mutate a newer cycle's state.
func (b *Breaker) AllowWithGeneration() (bool, uint64) {
	st := State(atomic.LoadInt32(&b.state))
	if st == StateClosed {
		return true, atomic.LoadUint64(&b.generation)
	}

	if st == StateOpen && b.monotonicNow() < atomic.LoadInt64(&b.openUntil) {
		return false, 0
	}

	// StateOpen (cooldown elapsed) or StateHalfOpen: synchronize under mu so state,
	// generation capture, and half-open probe ownership are strictly atomic (no ABA window).
	b.mu.Lock()
	defer b.mu.Unlock()

	st = State(atomic.LoadInt32(&b.state))
	switch st {
	case StateClosed:
		return true, atomic.LoadUint64(&b.generation)
	case StateOpen:
		if b.monotonicNow() < atomic.LoadInt64(&b.openUntil) {
			return false, 0
		}
		atomic.StoreInt64(&b.successCount, 0)
		atomic.StoreInt32(&b.halfOpenInFlight, 1)
		gen := atomic.AddUint64(&b.generation, 1)
		atomic.StoreInt32(&b.state, int32(StateHalfOpen))
		return true, gen
	case StateHalfOpen:
		if atomic.LoadInt32(&b.halfOpenInFlight) != 0 {
			return false, 0
		}
		atomic.StoreInt32(&b.halfOpenInFlight, 1)
		return true, atomic.LoadUint64(&b.generation)
	default:
		return false, 0
	}
}

// ReportSuccess records a successful call to the primary store.
func (b *Breaker) ReportSuccess() {
	b.ReportSuccessGen(atomic.LoadUint64(&b.generation))
}

// ReportSuccessGen records a successful call scoped to the generation returned by AllowWithGeneration.
func (b *Breaker) ReportSuccessGen(expectedGen uint64) {
	st := State(atomic.LoadInt32(&b.state))
	if st == StateClosed {
		if atomic.LoadUint64(&b.generation) == expectedGen {
			atomic.StoreInt64(&b.failureCount, 0)
		}
		return
	}

	if st == StateHalfOpen {
		b.mu.Lock()
		defer b.mu.Unlock()
		if State(atomic.LoadInt32(&b.state)) != StateHalfOpen || atomic.LoadUint64(&b.generation) != expectedGen {
			return
		}
		succ := atomic.AddInt64(&b.successCount, 1)
		if succ >= b.successThreshold {
			atomic.StoreInt64(&b.failureCount, 0)
			atomic.StoreInt64(&b.successCount, 0)
			atomic.StoreInt32(&b.halfOpenInFlight, 0)
			atomic.AddUint64(&b.generation, 1)
			atomic.StoreInt32(&b.state, int32(StateClosed))
		} else {
			atomic.StoreInt32(&b.halfOpenInFlight, 0)
		}
	}
}

// ReleaseProbe releases the half-open probe slot without recording a success or failure.
// Call this when an admitted probe is aborted for non-backend reasons (e.g., context.Canceled).
func (b *Breaker) ReleaseProbe() {
	b.ReleaseProbeGen(atomic.LoadUint64(&b.generation))
}

// ReleaseProbeGen releases the half-open probe slot only if the breaker is still in the
// exact half-open cycle identified by expectedGen.
func (b *Breaker) ReleaseProbeGen(expectedGen uint64) {
	if State(atomic.LoadInt32(&b.state)) != StateHalfOpen {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if State(atomic.LoadInt32(&b.state)) == StateHalfOpen && atomic.LoadUint64(&b.generation) == expectedGen {
		atomic.StoreInt32(&b.halfOpenInFlight, 0)
	}
}

// ReportFailure records a failed call to the primary store.
func (b *Breaker) ReportFailure() {
	b.ReportFailureGen(atomic.LoadUint64(&b.generation))
}

// ReportFailureGen records a failed call scoped to the generation returned by AllowWithGeneration.
func (b *Breaker) ReportFailureGen(expectedGen uint64) {
	st := State(atomic.LoadInt32(&b.state))
	if st == StateHalfOpen {
		b.trip(expectedGen)
		return
	}

	if st == StateClosed {
		if atomic.LoadUint64(&b.generation) != expectedGen {
			return
		}
		fails := atomic.AddInt64(&b.failureCount, 1)
		if fails >= b.failureThreshold {
			b.trip(expectedGen)
		}
	}
}

func (b *Breaker) trip(expectedGen uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if atomic.LoadUint64(&b.generation) != expectedGen {
		return
	}

	now := b.monotonicNow()
	atomic.StoreInt64(&b.openUntil, now+int64(b.cooldown))
	atomic.StoreInt64(&b.failureCount, 0)
	atomic.StoreInt64(&b.successCount, 0)
	atomic.StoreInt32(&b.halfOpenInFlight, 0)
	atomic.AddUint64(&b.generation, 1)
	atomic.StoreInt32(&b.state, int32(StateOpen))
}

// State returns the current State of the circuit breaker.
func (b *Breaker) State() State {
	return State(atomic.LoadInt32(&b.state))
}

// Reset resets the circuit breaker to closed state.
func (b *Breaker) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	atomic.StoreInt32(&b.state, int32(StateClosed))
	atomic.StoreInt64(&b.failureCount, 0)
	atomic.StoreInt64(&b.successCount, 0)
	atomic.StoreInt32(&b.halfOpenInFlight, 0)
	atomic.StoreInt64(&b.openUntil, 0)
	atomic.AddUint64(&b.generation, 1)
}
