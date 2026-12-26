package middleware_test

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"

	"github.com/bshome19/rateshield"
	"github.com/bshome19/rateshield/middleware"
)

// Limit each client IP to 1 request per second, with bursts of up to 2.
func ExampleStdlib() {
	limiter, err := rateshield.New(
		rateshield.WithRate(1),
		rateshield.WithCapacity(2),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = limiter.Close() }()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintln(w, "hello")
	})
	handler := middleware.Stdlib(middleware.Config{
		Limiter: limiter,
		Skip:    func(r *http.Request) bool { return r.URL.Path == "/health" },
	})(mux)

	// In a server, pass handler to http.ListenAndServe. Here, three requests from one client:
	for range 3 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
		handler.ServeHTTP(rec, req)
		fmt.Println(rec.Code, rec.Header().Get("X-RateLimit-Remaining"))
	}
	// Output:
	// 200 1
	// 200 0
	// 429 0
}
