package rateshield_test

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bshome19/rateshield"
)

func Example() {
	// 1 request per second, with bursts of up to 3.
	limiter, err := rateshield.New(
		rateshield.WithRate(1),
		rateshield.WithCapacity(3),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()

	for i := 1; i <= 4; i++ {
		res, err := limiter.Allow(context.Background(), "user-123")
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("request %d: allowed=%t remaining=%d\n", i, res.Allowed, res.Remaining)
	}
	// Output:
	// request 1: allowed=true remaining=2
	// request 2: allowed=true remaining=1
	// request 3: allowed=true remaining=0
	// request 4: allowed=false remaining=0
}

// Give each customer a limit that depends on their plan.
func ExampleWithPolicyResolver() {
	limiter, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.SlidingWindowCounterAlgorithm),
		rateshield.WithLimit(100), // free plan
		rateshield.WithWindow(time.Minute),
		rateshield.WithPolicyResolver(func(ctx context.Context, key string) (rateshield.Policy, bool) {
			if strings.HasPrefix(key, "pro:") {
				return rateshield.Policy{Limit: 5000, Window: time.Minute}, true
			}
			return rateshield.Policy{}, false // use the limiter's own limit
		}),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()

	for _, key := range []string{"free:alice", "pro:bob"} {
		res, err := limiter.Allow(context.Background(), key)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%s: %d of %d left\n", key, res.Remaining, res.Limit)
	}
	// Output:
	// free:alice: 99 of 100 left
	// pro:bob: 4999 of 5000 left
}

// Allow 10 requests per second and 1,000 per day.
func ExampleNewMulti() {
	perSecond, err := rateshield.New(
		rateshield.WithRate(10),
		rateshield.WithCapacity(10),
	)
	if err != nil {
		log.Fatal(err)
	}
	perDay, err := rateshield.New(
		rateshield.WithAlgorithm(rateshield.FixedWindowAlgorithm),
		rateshield.WithLimit(1000),
		rateshield.WithWindow(24*time.Hour),
	)
	if err != nil {
		log.Fatal(err)
	}

	// Shortest window first, so requests over the per-second limit do not use up the daily quota.
	limiter, err := rateshield.NewMulti(perSecond, perDay)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()

	res, err := limiter.AllowN(context.Background(), "user-123", 4)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Allowed, res.Remaining, res.Limit)
	// Output: true 6 10
}
