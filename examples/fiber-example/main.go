package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"time"

	"github.com/bshome19/rateshield/algorithms"
	rfiber "github.com/bshome19/rateshield/middleware/fiber"
	"github.com/bshome19/rateshield/store"
	"github.com/gofiber/fiber/v2"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	// Create store
	memStore := store.NewMemory()

	// Create limiter: 10 requests per minute
	limiter, err := algorithms.NewSlidingWindow(algorithms.SlidingWindowConfig{
		Limit:  10,
		Window: time.Minute,
		Store:  memStore,
	})
	if err != nil {
		_ = memStore.Close()
		return fmt.Errorf("failed to create limiter: %w", err)
	}
	defer func() { _ = memStore.Close() }()

	// Create Fiber app
	app := fiber.New(fiber.Config{
		AppName:               "rateshield Fiber Example",
		DisableStartupMessage: true,
		ReadTimeout:           5 * time.Second,
	})

	// Apply global rate limiting
	app.Use(rfiber.Fiber(rfiber.FiberConfig{
		Limiter:      limiter,
		KeyExtractor: rfiber.FiberKeyByIP(),
	}))

	// Root endpoint
	app.Get("/", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"message": "Welcome to rateshield with Fiber!",
			"time":    time.Now().Format(time.RFC3339),
		})
	})

	// Health check (skip rate limiting)
	app.Get("/health", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok"})
	})

	// API group with stricter limits
	apiLimiter, err := algorithms.NewTokenBucket(algorithms.TokenBucketConfig{
		Rate:     2,
		Capacity: 5,
		Store:    memStore,
	})
	if err != nil {
		return fmt.Errorf("failed to create API limiter: %w", err)
	}

	api := app.Group("/api")
	api.Use(rfiber.Fiber(rfiber.FiberConfig{
		Limiter:      apiLimiter,
		KeyExtractor: rfiber.FiberKeyByIPAndRoute(),
	}))

	api.Get("/users", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"users": []string{"alice", "bob", "charlie"},
		})
	})

	api.Get("/posts", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"posts": []string{"Hello World", "My First Post"},
		})
	})

	// Get port from environment or find available one
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	// Try to get a listener on the port
	addr := ":" + port
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Printf("⚠️  Port %s is in use, finding available port...\n", port)
		listener, err = net.Listen("tcp", ":0")
		if err != nil {
			return fmt.Errorf("failed to find available port: %w", err)
		}
	}

	actualPort := listener.Addr().(*net.TCPAddr).Port

	fmt.Println()
	fmt.Println("🚦 Fiber server starting with rateshield rate limiting")
	fmt.Printf("🌐 Server running on http://localhost:%d\n", actualPort)
	fmt.Println()
	fmt.Printf("Try: curl http://localhost:%d/\n", actualPort)
	fmt.Printf("Try: curl http://localhost:%d/api/users\n", actualPort)
	fmt.Println()
	fmt.Println("Press Ctrl+C to stop the server")
	fmt.Println()

	// Serve using the listener
	if err := app.Listener(listener); err != nil {
		return fmt.Errorf("server failed: %w", err)
	}
	return nil
}
