SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c

.PHONY: help test test-race test-redis fuzz bench bench-all fmt-check vet lint vuln build check \
        clean cover profile release-check release-root release-bump release-submodules \
        release-verify

MOD_ROOT             := github.com/bshome19/rateshield
PUBLISHED_SUBMODULES := store/redis middleware/chi middleware/echo middleware/fiber middleware/gin
ALL_SUBMODULES       := $(PUBLISHED_SUBMODULES) e2e examples
GO_MODULES           := . $(ALL_SUBMODULES)
TEST_MODULES         := . $(PUBLISHED_SUBMODULES) e2e
RELEASE_SUBMODULES   ?= $(PUBLISHED_SUBMODULES)
GOVULNCHECK_VERSION  := v1.11.0
GOLANGCI_LINT        ?= golangci-lint
PROXY_RETRIES        ?= 12

help:
	@echo "Development targets:"
	@echo "  make test              Run unit tests across all testable modules"
	@echo "  make test-race         Run unit tests with -race -shuffle=on"
	@echo "  make test-redis        Run Redis tests against real servers (requires Docker)"
	@echo "  make fuzz              Run short fuzz smoke tests (root + store)"
	@echo "  make bench             Run algorithm benchmarks (no unit tests)"
	@echo "  make bench-all         Run benchmarks across all testable modules"
	@echo "  make check             Run fmt-check, mod verify, vet, build, test-race"
	@echo "  make lint              Run golangci-lint across all modules"
	@echo "  make vuln              Run govulncheck across all modules"
	@echo "  make cover             Generate HTML coverage report for root module"
	@echo "  make profile           Capture CPU and memory profiles for algorithms"
	@echo "  make clean             Remove generated profiles, coverage, and test binaries"
	@echo ""
	@echo "Release targets (requires VERSION=vX.Y.Z):"
	@echo "  make release-root VERSION=v0.3.0        Tag & push root, wait for proxy.golang.org"
	@echo "  make release-bump VERSION=v0.3.0        Create & push sub-module bump PR branch"
	@echo "  make release-submodules VERSION=v0.3.0  Tag & push published sub-modules on main"
	@echo "  make release-verify VERSION=v0.3.0      Smoke-test published modules from proxy"
	@echo ""
	@echo "Optional overrides:"
	@echo "  SKIP_CHANGELOG_CHECK=1                  Allow release-root without a CHANGELOG header"
	@echo "  RELEASE_SUBMODULES=\"store/redis\"        Target a subset (or \"\" for root-only verify)"
	@echo "  PROXY_RETRIES=24                        Adjust proxy.golang.org wait attempts (5s each)"

# Run all tests across all testable modules
test:
	@for mod in $(TEST_MODULES); do \
		echo "==> go test $$mod"; \
		(cd "$$mod" && go test -shuffle=on ./...) || exit 1; \
	done

# Run all tests with race detector and shuffle across all testable modules
test-race:
	@for mod in $(TEST_MODULES); do \
		echo "==> go test -race -shuffle=on $$mod"; \
		(cd "$$mod" && go test -race -shuffle=on -count=1 ./...) || exit 1; \
	done

# Run store/redis integration tests against real Redis (standalone + cluster) in Docker.
# Override the server with REDIS_IMAGE=redis:6.2-alpine
test-redis:
	@./scripts/test-redis.sh

# Run short fuzz smoke checks
fuzz:
	go test -fuzz=FuzzKeyExtractor -fuzztime=3s .
	go test -fuzz=FuzzMemoryStore -fuzztime=3s ./store

# Run benchmarks (algorithms only, skipping unit tests)
bench:
	go test -run='^$$' -bench=. -benchmem -benchtime=3s ./algorithms/

# Run all benchmarks across all testable modules
bench-all:
	@for mod in $(TEST_MODULES); do \
		echo "==> go test -bench $$mod"; \
		(cd "$$mod" && go test -run='^$$' -bench=. -benchmem ./...) || exit 1; \
	done

# Check gofmt formatting
fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

# Run go mod verify + go vet across all modules
vet:
	@for mod in $(GO_MODULES); do \
		echo "==> go mod verify & go vet $$mod"; \
		(cd "$$mod" && go mod verify && go vet ./...) || exit 1; \
	done

# Run linter across all modules (requires golangci-lint)
lint:
	@gopath_bin="$$(go env GOPATH)/bin"; \
	export PATH="$$gopath_bin:$$PATH"; \
	ROOT=$$(pwd); \
	for mod in $(GO_MODULES); do \
		echo "==> golangci-lint $$mod"; \
		(cd "$$mod" && $(GOLANGCI_LINT) run --config="$$ROOT/.golangci.yml" ./...) || exit 1; \
	done

# Run vulnerability scan across all modules
vuln:
	@gopath_bin="$$(go env GOPATH)/bin"; \
	export PATH="$$gopath_bin:$$PATH"; \
	command -v govulncheck >/dev/null || go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION); \
	for mod in $(GO_MODULES); do \
		echo "==> govulncheck $$mod"; \
		(cd "$$mod" && govulncheck ./...) || exit 1; \
	done

# Build all modules
build:
	@for mod in $(GO_MODULES); do \
		echo "==> go build $$mod"; \
		(cd "$$mod" && go build ./...) || exit 1; \
	done

# Local CI mirror
check: fmt-check vet build test-race

# Generate coverage report for core module
cover:
	go test -race -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report: coverage.html"

# CPU & memory profiling (algorithms only, skipping unit tests)
profile:
	go test -run='^$$' -cpuprofile=cpu.pprof -memprofile=mem.pprof -bench=. -benchtime=5s ./algorithms/
	@echo "CPU profile: cpu.pprof"
	@echo "Memory profile: mem.pprof"
	@echo "View with: go tool pprof cpu.pprof"

# Clean generated files
clean:
	rm -rf coverage
	rm -f *.pprof *.prof coverage.out coverage.html *.test

# ==========================================
# Multi-Module Release Automation
# ==========================================

release-check:
	@ver="$(VERSION)"; \
	if [[ -z "$$ver" ]]; then \
		echo "ERROR: VERSION is required (e.g., make release-root VERSION=v0.3.0)" >&2; \
		exit 1; \
	fi; \
	if ! [[ "$$ver" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$ ]]; then \
		echo "ERROR: VERSION '$$ver' must match Go SemVer vX.Y.Z or vX.Y.Z-prerelease" >&2; \
		exit 1; \
	fi; \
	if [[ -n "$$(git status --porcelain)" ]]; then \
		echo "ERROR: Working tree is dirty. Commit or stash changes first." >&2; \
		exit 1; \
	fi

# Step 1: Pull main, verify CHANGELOG header, tag root, push tag (triggers release.yml), wait for proxy.golang.org
release-root: release-check
	@ver="$(VERSION)"; \
	ver_no_v="$${ver#v}"; \
	git checkout main; \
	git pull --ff-only origin main; \
	git fetch --tags origin; \
	if [[ "$${SKIP_CHANGELOG_CHECK:-0}" != "1" ]] && ! awk -v h="## [$$ver_no_v]" 'index($$0, h) == 1 { found=1; exit } END { exit !found }' CHANGELOG.md; then \
		echo "ERROR: CHANGELOG.md is missing a line starting with '## [$$ver_no_v]'. Stamp it before merging to main (or pass SKIP_CHANGELOG_CHECK=1)." >&2; \
		exit 1; \
	fi; \
	if git rev-parse -q --verify "refs/tags/$$ver" >/dev/null; then \
		echo "ERROR: Tag $$ver already exists locally." >&2; \
		exit 1; \
	fi; \
	if git ls-remote --exit-code --tags origin "refs/tags/$$ver" >/dev/null 2>&1; then \
		echo "ERROR: Tag $$ver already exists on origin." >&2; \
		exit 1; \
	fi; \
	git tag -a "$$ver" -m "Release $$ver"; \
	git push origin "$$ver"; \
	indexed=0; \
	for i in $$(seq 1 $(PROXY_RETRIES)); do \
		if curl -fsS "https://proxy.golang.org/$(MOD_ROOT)/@v/$$ver.info" >/dev/null; then \
			echo "==> Indexed on proxy.golang.org: $$ver"; \
			indexed=1; \
			break; \
		fi; \
		echo "Waiting for proxy.golang.org ($$i/$(PROXY_RETRIES))..."; \
		sleep 5; \
	done; \
	if [[ "$$indexed" -ne 1 ]]; then \
		echo "ERROR: Timed out waiting for proxy.golang.org to index $$ver." >&2; \
		exit 1; \
	fi; \
	echo "==> Next: make release-bump VERSION=$$ver"

# Step 2: Create PR branch bumping all sub-modules to VERSION, test them against the published
# root (GOWORK=off), commit & push
release-bump: release-check
	@ver="$(VERSION)"; \
	export GOWORK=off; \
	branch="chore/release-submodules-$$ver"; \
	git checkout main; \
	git pull --ff-only origin main; \
	if git rev-parse -q --verify "refs/heads/$$branch" >/dev/null; then \
		echo "ERROR: Local branch $$branch already exists." >&2; \
		exit 1; \
	fi; \
	git checkout -b "$$branch"; \
	for mod in $(ALL_SUBMODULES); do \
		echo "==> go mod edit $$mod -> $(MOD_ROOT)@$$ver"; \
		(cd "$$mod" && go mod edit -require="$(MOD_ROOT)@$$ver") || exit 1; \
	done; \
	for mod in $(PUBLISHED_SUBMODULES) e2e; do \
		echo "==> tidy, verify & test $$mod"; \
		(cd "$$mod" && go mod tidy && go mod verify && go test -race -shuffle=on -count=1 ./...) || exit 1; \
	done; \
	echo "==> tidy, verify & build examples"; \
	(cd examples && go mod tidy && go mod verify && go build ./...) || exit 1; \
	for mod in $(PUBLISHED_SUBMODULES); do \
		if grep -qE '^[[:space:]]*replace([[:space:]]|\(|$$)' "$$mod/go.mod"; then \
			echo "ERROR: $$mod/go.mod contains a replace directive." >&2; \
			exit 1; \
		fi; \
	done; \
	for mod in $(ALL_SUBMODULES); do \
		git add "$$mod/go.mod"; \
		if [[ -f "$$mod/go.sum" ]]; then git add "$$mod/go.sum"; fi; \
	done; \
	git commit -m "chore(release): require rateshield $$ver across sub-modules"; \
	git log -n 1 --format="%h %an <%ae> | %cn <%ce>"; \
	git push -u origin "$$branch"; \
	echo "==> Open and merge the PR for $$branch, then run: make release-submodules VERSION=$$ver"

# Step 3: After bump PR merges, tag published sub-modules (override RELEASE_SUBMODULES for a subset)
release-submodules: release-check
	@ver="$(VERSION)"; \
	export GOWORK=off; \
	if [[ -z "$(strip $(RELEASE_SUBMODULES))" ]]; then \
		echo "ERROR: RELEASE_SUBMODULES is empty." >&2; \
		exit 1; \
	fi; \
	for mod in $(RELEASE_SUBMODULES); do \
		case " $(PUBLISHED_SUBMODULES) " in \
			*" $$mod "*) ;; \
			*) echo "ERROR: '$$mod' is not in PUBLISHED_SUBMODULES ($(PUBLISHED_SUBMODULES))." >&2; exit 1 ;; \
		esac; \
	done; \
	git checkout main; \
	git pull --ff-only origin main; \
	git fetch --tags origin; \
	for mod in $(RELEASE_SUBMODULES); do \
		actual=$$(cd "$$mod" && go list -m -f '{{.Version}}' "$(MOD_ROOT)"); \
		if [[ "$$actual" != "$$ver" ]]; then \
			echo "ERROR: $$mod requires $(MOD_ROOT) $$actual, expected $$ver. Merge bump PR first." >&2; \
			exit 1; \
		fi; \
		if grep -qE '^[[:space:]]*replace([[:space:]]|\(|$$)' "$$mod/go.mod"; then \
			echo "ERROR: $$mod/go.mod contains a replace directive." >&2; \
			exit 1; \
		fi; \
		tag="$$mod/$$ver"; \
		if git rev-parse -q --verify "refs/tags/$$tag" >/dev/null; then \
			echo "ERROR: Tag $$tag already exists locally." >&2; \
			exit 1; \
		fi; \
		if git ls-remote --exit-code --tags origin "refs/tags/$$tag" >/dev/null 2>&1; then \
			echo "ERROR: Tag $$tag already exists on origin." >&2; \
			exit 1; \
		fi; \
		echo "==> verify & test $$mod against published $(MOD_ROOT)@$$ver"; \
		(cd "$$mod" && go mod verify && go test -race -shuffle=on -count=1 ./...) || exit 1; \
	done; \
	tags=(); \
	for mod in $(RELEASE_SUBMODULES); do \
		tag="$$mod/$$ver"; \
		git tag -a "$$tag" -m "$$mod $$ver"; \
		tags+=("$$tag"); \
	done; \
	git push origin "$${tags[@]}"; \
	for mod in $(RELEASE_SUBMODULES); do \
		curl -fsS "https://proxy.golang.org/$(MOD_ROOT)/$$mod/@v/$$ver.info" >/dev/null || true; \
	done; \
	git tag -l "*$$ver"

# Step 4: Verify published root + sub-modules install and build cleanly from proxy.golang.org
release-verify:
	@ver="$(VERSION)"; \
	if [[ -z "$$ver" ]]; then \
		echo "ERROR: VERSION is required (e.g., make release-verify VERSION=v0.3.0)" >&2; \
		exit 1; \
	fi; \
	if ! [[ "$$ver" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$ ]]; then \
		echo "ERROR: VERSION '$$ver' must match Go SemVer vX.Y.Z or vX.Y.Z-prerelease" >&2; \
		exit 1; \
	fi; \
	for mod in $(RELEASE_SUBMODULES); do \
		case " $(PUBLISHED_SUBMODULES) " in \
			*" $$mod "*) ;; \
			*) echo "ERROR: '$$mod' is not in PUBLISHED_SUBMODULES ($(PUBLISHED_SUBMODULES))." >&2; exit 1 ;; \
		esac; \
	done; \
	tmp="$$(mktemp -d)"; \
	trap 'GOMODCACHE="$${tmp}/modcache" go clean -modcache 2>/dev/null || true; rm -rf "$${tmp}"' EXIT; \
	export GOPROXY="https://proxy.golang.org"; \
	export GOSUMDB="sum.golang.org"; \
	export GOPRIVATE=""; \
	export GOWORK="off"; \
	export GOMODCACHE="$$tmp/modcache"; \
	mkdir -p "$$tmp/core"; \
	printf '%s\n' \
		'package main' \
		'import (' \
		'	_ "$(MOD_ROOT)"' \
		'	_ "$(MOD_ROOT)/algorithms"' \
		'	_ "$(MOD_ROOT)/middleware"' \
		'	_ "$(MOD_ROOT)/store"' \
		')' \
		'func main() {}' > "$$tmp/core/main.go"; \
	echo "==> Verifying core module $(MOD_ROOT)@$$ver (zero external deps)"; \
	( \
		cd "$$tmp/core" && \
		go mod init verifycore >/dev/null && \
		go get "$(MOD_ROOT)@$$ver" && \
		go mod tidy && \
		go build . && \
		deps="$$(go list -m all)" && \
		echo "$$deps" && \
		dep_count="$$(echo "$$deps" | wc -l | tr -d ' ')" && \
		if [[ "$$dep_count" -ne 2 ]]; then \
			echo "ERROR: core module pulled unexpected external dependencies" >&2; \
			exit 1; \
		fi && \
		actual="$$(go list -m -f '{{.Version}}' "$(MOD_ROOT)")" && \
		if [[ "$$actual" != "$$ver" ]]; then \
			echo "ERROR: $(MOD_ROOT) resolved to $$actual, expected $$ver" >&2; \
			exit 1; \
		fi \
	); \
	if [[ -n "$(strip $(RELEASE_SUBMODULES))" ]]; then \
		mkdir -p "$$tmp/all"; \
		{ \
			echo 'package main'; \
			echo 'import ('; \
			echo '	_ "$(MOD_ROOT)"'; \
			for mod in $(RELEASE_SUBMODULES); do \
				echo "	_ \"$(MOD_ROOT)/$$mod\""; \
			done; \
			echo ')'; \
			echo 'func main() {}'; \
		} > "$$tmp/all/main.go"; \
		echo "==> Verifying sub-modules at $$ver: $(RELEASE_SUBMODULES)"; \
		( \
			cd "$$tmp/all" && \
			go mod init verifyall >/dev/null && \
			pkgs=("$(MOD_ROOT)@$$ver") && \
			for mod in $(RELEASE_SUBMODULES); do \
				pkgs+=("$(MOD_ROOT)/$$mod@$$ver"); \
			done && \
			go get "$${pkgs[@]}" && \
			go mod tidy && \
			go build . && \
			for mod in "$(MOD_ROOT)" $(patsubst %,$(MOD_ROOT)/%,$(RELEASE_SUBMODULES)); do \
				actual="$$(go list -m -f '{{.Version}}' "$$mod")"; \
				echo "$$mod $$actual"; \
				if [[ "$$actual" != "$$ver" ]]; then \
					echo "ERROR: $$mod resolved to $$actual, expected $$ver" >&2; \
					exit 1; \
				fi; \
			done \
		); \
	fi; \
	echo "==> PASS: $(MOD_ROOT) $$ver verified cleanly from proxy.golang.org"
