package store

import (
	"math"
	"math/rand/v2"
	"testing"
)

// Waiting for exactly the returned time must yield enough tokens, computed as AllowTokenBucket refills them,
// and the wait must not be noticeably longer than needed.
func TestTokenWait_IsLongEnoughButNotLonger(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // reproducible test input
	for range 200_000 {
		rate := math.Exp(rng.Float64()*25 - 10) // about 0.00005 to 3 million tokens per second
		n := float64(1 + rng.IntN(1000))
		tokens := rng.Float64() * n
		wait := tokenWait(tokens, n, rate)
		if got := tokens + wait.Seconds()*rate; got < n {
			t.Fatalf("tokens=%v n=%v rate=%v: %v after waiting %v, want at least n", tokens, n, rate, got, wait)
		}
		if exact := (n - tokens) / rate * 1e9; float64(wait) > exact+2+exact*1e-14 {
			t.Fatalf("tokens=%v n=%v rate=%v: wait %d ns, exact %v ns", tokens, n, rate, wait, exact)
		}
	}
	for _, rate := range []float64{math.SmallestNonzeroFloat64, 1e-300, 1e-12, math.MaxFloat64} {
		if wait := tokenWait(0, 1, rate); wait <= 0 {
			t.Errorf("rate %v: wait %v, want more than 0", rate, wait)
		}
	}
	if wait := tokenWait(0, math.MaxInt64, 1e-9); wait != math.MaxInt64 {
		t.Errorf("wait %v, want the longest duration", wait)
	}
}
