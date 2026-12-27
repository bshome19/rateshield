package circuit

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBreaker_Lifecycle(t *testing.T) {
	cb := New(Config{
		FailureThreshold: 3,
		SuccessThreshold: 2,
		Cooldown:         50 * time.Millisecond,
	})

	if cb.State() != StateClosed {
		t.Fatalf("expected closed, got %v", cb.State())
	}
	if !cb.Allow() {
		t.Fatal("expected allow on closed breaker")
	}

	// 2 failures should not trip
	cb.ReportFailure()
	cb.ReportFailure()
	if cb.State() != StateClosed {
		t.Fatalf("expected still closed after 2 failures")
	}

	// 3rd failure trips the breaker to Open
	cb.ReportFailure()
	if cb.State() != StateOpen {
		t.Fatalf("expected open after 3 failures, got %v", cb.State())
	}
	if cb.Allow() {
		t.Fatal("expected allow to be false when open")
	}

	// Wait for cooldown
	time.Sleep(60 * time.Millisecond)

	// Now should transition to HalfOpen and allow probe
	if !cb.Allow() {
		t.Fatal("expected allow on half-open breaker")
	}
	if cb.State() != StateHalfOpen {
		t.Fatalf("expected half-open after cooldown, got %v", cb.State())
	}

	// First success in half-open
	cb.ReportSuccess()
	if cb.State() != StateHalfOpen {
		t.Fatalf("expected half-open after 1 success, got %v", cb.State())
	}

	// Second success should close the breaker
	cb.ReportSuccess()
	if cb.State() != StateClosed {
		t.Fatalf("expected closed after 2 successes, got %v", cb.State())
	}

	// Reset test
	cb.ReportFailure()
	cb.ReportFailure()
	cb.ReportFailure()
	if cb.State() != StateOpen {
		t.Fatalf("expected open")
	}
	cb.Reset()
	if cb.State() != StateClosed {
		t.Fatalf("expected closed after reset")
	}
}

func TestBreaker_HalfOpenFailure(t *testing.T) {
	cb := New(Config{
		FailureThreshold: 1,
		SuccessThreshold: 2,
		Cooldown:         20 * time.Millisecond,
	})

	cb.ReportFailure()
	if cb.State() != StateOpen {
		t.Fatal("expected open")
	}

	time.Sleep(30 * time.Millisecond)
	if !cb.Allow() {
		t.Fatal("expected allow")
	}

	// Probe fails -> trips immediately back to open
	cb.ReportFailure()
	if cb.State() != StateOpen {
		t.Fatalf("expected open after failed probe, got %v", cb.State())
	}
	if cb.State().String() != "OPEN" {
		t.Fatalf("expected State.String() == OPEN, got %s", cb.State().String())
	}
}

func TestBreaker_HalfOpenSingleProbeConcurrent(t *testing.T) {
	cb := New(Config{
		FailureThreshold: 1,
		SuccessThreshold: 2,
		Cooldown:         15 * time.Millisecond,
	})

	cb.ReportFailure()
	if cb.State() != StateOpen {
		t.Fatalf("expected open state")
	}

	time.Sleep(25 * time.Millisecond)

	const workers = 50
	var admitted int64
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if cb.Allow() {
				atomic.AddInt64(&admitted, 1)
			}
		}()
	}

	close(start)
	wg.Wait()

	if admitted != 1 {
		t.Fatalf("expected strictly 1 in-flight probe in StateHalfOpen, got %d", admitted)
	}
}

func TestBreaker_ReleaseProbe(t *testing.T) {
	cb := New(Config{
		FailureThreshold: 1,
		SuccessThreshold: 1,
		Cooldown:         15 * time.Millisecond,
	})

	cb.ReportFailure()
	time.Sleep(25 * time.Millisecond)

	if !cb.Allow() {
		t.Fatal("expected first half-open probe to be admitted")
	}
	if cb.Allow() {
		t.Fatal("expected concurrent half-open probe to be blocked while in flight")
	}

	// Simulate aborted probe (e.g., context.Canceled): must release probe slot without tripping.
	cb.ReleaseProbe()
	if cb.State() != StateHalfOpen {
		t.Fatalf("expected state to remain HALF_OPEN after ReleaseProbe, got %v", cb.State())
	}
	if !cb.Allow() {
		t.Fatal("expected next half-open probe to be admitted after ReleaseProbe")
	}

	cb.ReportSuccess()
	if cb.State() != StateClosed {
		t.Fatalf("expected state CLOSED after successful retry probe, got %v", cb.State())
	}
}

func TestBreaker_HalfOpenABAGenerationSafety(t *testing.T) {
	cb := New(Config{
		FailureThreshold: 1,
		SuccessThreshold: 1,
		Cooldown:         10 * time.Millisecond,
	})

	// Enter half-open cycle 1 and capture stale generation.
	cb.ReportFailure()
	time.Sleep(15 * time.Millisecond)
	allowed1, gen1 := cb.AllowWithGeneration()
	if !allowed1 {
		t.Fatal("expected cycle 1 probe to be admitted")
	}

	// Reset and enter a brand-new half-open cycle 2.
	cb.Reset()
	cb.ReportFailure()
	time.Sleep(15 * time.Millisecond)
	allowed2, gen2 := cb.AllowWithGeneration()
	if !allowed2 || gen2 == gen1 {
		t.Fatalf("expected new half-open cycle generation (allowed=%v gen1=%d gen2=%d)", allowed2, gen1, gen2)
	}

	// Delayed ReportSuccessGen / ReleaseProbeGen / ReportFailureGen from stale cycle 1 must be ignored.
	cb.ReportSuccessGen(gen1)
	if cb.State() != StateHalfOpen {
		t.Fatalf("stale ReportSuccessGen must not close newer half-open cycle, got %v", cb.State())
	}
	cb.ReleaseProbeGen(gen1)
	if again, _ := cb.AllowWithGeneration(); again {
		t.Fatal("stale ReleaseProbeGen must not release newer half-open cycle's probe slot")
	}
	cb.ReportFailureGen(gen1)
	if cb.State() != StateHalfOpen {
		t.Fatalf("stale ReportFailureGen must not trip newer half-open cycle, got %v", cb.State())
	}

	// Concurrent stale completions must remain race-free and keep cycle 2 intact.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cb.ReportSuccessGen(gen1)
			cb.ReleaseProbeGen(gen1)
			cb.ReportFailureGen(gen1)
		}()
	}
	wg.Wait()
	if cb.State() != StateHalfOpen {
		t.Fatalf("expected cycle 2 to remain HALF_OPEN, got %v", cb.State())
	}

	// Valid completion from cycle 2 closes cleanly.
	cb.ReportSuccessGen(gen2)
	if cb.State() != StateClosed {
		t.Fatalf("expected cycle 2 ReportSuccessGen to close breaker, got %v", cb.State())
	}
}

// Only failures in a row open the breaker: occasional errors on a healthy server must not.
func TestBreaker_SuccessResetsFailureCount(t *testing.T) {
	cb := New(Config{FailureThreshold: 2})
	for range 5 {
		cb.ReportFailure()
		cb.ReportSuccess()
	}
	if got := cb.State(); got != StateClosed {
		t.Errorf("state = %v after alternating failures and successes, want CLOSED", got)
	}
	cb.ReportFailure()
	cb.ReportFailure()
	if got := cb.State(); got != StateOpen {
		t.Errorf("state = %v after two failures in a row, want OPEN", got)
	}
}

func TestState_String(t *testing.T) {
	for state, want := range map[State]string{StateClosed: "CLOSED", StateOpen: "OPEN", StateHalfOpen: "HALF_OPEN", State(99): "UNKNOWN"} {
		if got := state.String(); got != want {
			t.Errorf("State(%d) = %q, want %q", int32(state), got, want)
		}
	}
}

// report reports a call for each character of calls: 'x' failed, '.' succeeded.
func report(b *Breaker, calls string) {
	for _, c := range calls {
		if c == 'x' {
			b.ReportFailure()
		} else {
			b.ReportSuccess()
		}
	}
}

func TestBreaker_FailureRate(t *testing.T) {
	third := strings.Repeat("..x", 100)
	tests := []struct {
		name  string
		rate  float64
		calls string
		want  State
	}{
		{"off by default", 0, third, StateClosed},
		{"one in three over 30%", 0.3, third, StateOpen},
		{"one in three under 50%", 0.5, third, StateClosed},
		{"exactly at the rate", 0.25, strings.Repeat("...x", 5), StateOpen},
		{"too few calls", 0.25, strings.Repeat("x...", 4) + "..x", StateClosed},
		{"consecutive failures still count", 0.9, "xxxxx", StateOpen},
		{"rate of 1", 1, third, StateClosed},
	}
	for _, tt := range tests {
		b := New(Config{FailureRate: tt.rate})
		report(b, tt.calls)
		if got := b.State(); got != tt.want {
			t.Errorf("%s: state %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestBreaker_FailureRateForgetsOldCalls(t *testing.T) {
	advance := func(b *Breaker, d time.Duration) { b.startTime = b.startTime.Add(-d) }

	b := New(Config{FailureRate: 0.3})
	report(b, strings.Repeat("..x", 6)) // 18 calls
	advance(b, RateWindow)
	report(b, strings.Repeat("..x", 6))
	if got := b.State(); got != StateClosed {
		t.Fatalf("calls from two windows were added up: state %v", got)
	}

	// Many earlier successes must not hide an outage that begins later.
	report(b, strings.Repeat(".", 10_000))
	advance(b, RateWindow)
	report(b, strings.Repeat("..x", 7))
	if got := b.State(); got != StateOpen {
		t.Fatalf("state %v, want open", got)
	}

	// After recovering, the failures that opened the circuit no longer count.
	advance(b, time.Minute)
	for range 2 {
		allowed, gen := b.AllowWithGeneration()
		if !allowed {
			t.Fatal("no probe was allowed after the cooldown")
		}
		b.ReportSuccessGen(gen)
	}
	report(b, strings.Repeat(".", 15)+"x")
	if got := b.State(); got != StateClosed {
		t.Fatalf("state after recovering %v, want closed", got)
	}
}

// The cooldown can be shorter than RateWindow, so opening must clear the counts itself.
func TestBreaker_FailureRateStartsAfreshAfterOpening(t *testing.T) {
	b := New(Config{FailureRate: 0.3, Cooldown: time.Second, SuccessThreshold: 1})
	report(b, strings.Repeat("..x", 7))
	if got := b.State(); got != StateOpen {
		t.Fatalf("state %v, want open", got)
	}
	b.startTime = b.startTime.Add(-2 * time.Second)
	allowed, gen := b.AllowWithGeneration()
	if !allowed {
		t.Fatal("no probe was allowed after the cooldown")
	}
	b.ReportSuccessGen(gen)
	report(b, "x")
	if got := b.State(); got != StateClosed {
		t.Fatalf("one failure after recovering: state %v, want closed", got)
	}
}

func TestBreaker_FailureRateIsSafeForConcurrentUse(t *testing.T) {
	b := New(Config{FailureRate: 0.3, FailureThreshold: 1 << 40, Cooldown: time.Hour})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 300 {
				allowed, gen := b.AllowWithGeneration()
				if !allowed {
					return
				}
				if (i+j)%2 == 0 {
					b.ReportFailureGen(gen)
				} else {
					b.ReportSuccessGen(gen)
				}
			}
		}()
	}
	wg.Wait()
	if got := b.State(); got != StateOpen {
		t.Fatalf("state %v, want open", got)
	}
}
