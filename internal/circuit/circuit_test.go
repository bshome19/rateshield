package circuit

import (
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
