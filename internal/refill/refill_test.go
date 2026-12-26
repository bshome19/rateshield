package refill

import (
	"math"
	"testing"
	"time"
)

func TestTTL(t *testing.T) {
	tests := []struct {
		name     string
		ttl      time.Duration
		rate     float64
		capacity int64
		want     time.Duration
	}{
		{"long enough is unchanged", time.Hour, 10, 20, time.Hour},
		{"raised to refill time", time.Hour, 100.0 / 86400, 100, 24*time.Hour + margin},
		{"tiny rate saturates", time.Hour, 1e-20, 1, math.MaxInt64},
		{"subnormal rate saturates", time.Hour, math.SmallestNonzeroFloat64, math.MaxInt64, math.MaxInt64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TTL(tt.ttl, tt.rate, tt.capacity)
			if diff := got - tt.want; diff < -time.Millisecond || diff > time.Millisecond {
				t.Fatalf("TTL = %v, want %v", got, tt.want)
			}
		})
	}
}
