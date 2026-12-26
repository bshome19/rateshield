// Package refill computes how long token bucket state must be retained.
package refill

import (
	"math"
	"time"
)

// margin absorbs millisecond truncation and rounding in storage backends.
const margin = time.Second

// TTL returns ttl, raised if needed so that a token bucket's state outlives a complete refill.
// State dropped any sooner would be recreated as a full bucket, letting clients exceed the limit.
// rate must be finite and positive.
func TTL(ttl time.Duration, rate float64, capacity int64) time.Duration {
	secs := float64(capacity) / rate
	if secs >= (math.MaxInt64-float64(margin))/float64(time.Second) {
		return math.MaxInt64
	}
	return max(ttl, time.Duration(secs*float64(time.Second))+margin)
}
