.PHONY: test test-race bench bench-all lint vet build clean cover profile

GO_MODULES   := . store/redis middleware/gin middleware/fiber middleware/echo middleware/chi e2e examples
TEST_MODULES := . store/redis middleware/gin middleware/fiber middleware/echo middleware/chi e2e

# Run all tests across all modules
test:
	@for mod in $(TEST_MODULES); do \
		echo "==> go test $$mod"; \
		(cd $$mod && go test -shuffle=on ./...) || exit 1; \
	done

# Run all tests with race detector and shuffle across all modules
test-race:
	@for mod in $(TEST_MODULES); do \
		echo "==> go test -race -shuffle=on $$mod"; \
		(cd $$mod && go test -race -shuffle=on -count=1 ./...) || exit 1; \
	done

# Run benchmarks (algorithms only)
bench:
	go test -bench=. -benchmem -benchtime=3s ./algorithms/

# Run all benchmarks across all packages
bench-all:
	go test -bench=. -benchmem ./...

# Run go vet across all modules
vet:
	@for mod in $(GO_MODULES); do \
		echo "==> go vet $$mod"; \
		(cd $$mod && go vet ./...) || exit 1; \
	done

# Run linter across all modules (requires golangci-lint)
lint:
	@ROOT=$$(pwd); \
	for mod in $(GO_MODULES); do \
		echo "==> golangci-lint $$mod"; \
		(cd $$mod && golangci-lint run --config="$$ROOT/.golangci.yml" ./...) || exit 1; \
	done

# Build all modules
build:
	@for mod in $(GO_MODULES); do \
		echo "==> go build $$mod"; \
		(cd $$mod && go build ./...) || exit 1; \
	done

# Generate coverage report for core module
cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report: coverage.html"

# CPU profiling
profile:
	go test -cpuprofile=cpu.pprof -memprofile=mem.pprof -bench=. -benchtime=5s ./algorithms/
	@echo "CPU profile: cpu.pprof"
	@echo "Memory profile: mem.pprof"
	@echo "View with: go tool pprof cpu.pprof"

# Clean generated files
clean:
	rm -f cpu.pprof mem.pprof coverage.out coverage.html
	rm -f *.test
