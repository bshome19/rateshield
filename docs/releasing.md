# Releasing `rateshield` (Multi-Module Workflow)

`rateshield` ships a zero-dependency root module plus five independent published sub-modules (`store/redis`, `middleware/chi`, `middleware/echo`, `middleware/fiber`, `middleware/gin`). Because Go requires per-module tags and ignores `replace` directives in transitive dependencies, releases use two PRs and four `Makefile` commands (plus `.github/workflows/release.yml`, which automatically publishes the GitHub Release when a root tag is pushed):

1. Stamp `## [X.Y.Z] - YYYY-MM-DD` in `CHANGELOG.md` on your feature/fix PR and merge into `main`.
2. `make release-root VERSION=vX.Y.Z` — tags & pushes root (triggering `.github/workflows/release.yml`) and waits for `proxy.golang.org` to index it.
3. `make release-bump VERSION=vX.Y.Z` — creates a PR branch bumping all sub-modules to `vX.Y.Z`, tidies/tests every module, verifies no `replace` directives leaked into published sub-modules, and pushes the branch. Merge that PR into `main`.
4. `make release-submodules VERSION=vX.Y.Z` — pulls `main`, tags & pushes all five published sub-modules, and warms `proxy.golang.org`.
5. `make release-verify VERSION=vX.Y.Z` — smoke-tests the published modules from `proxy.golang.org` / `sum.golang.org` in a clean temporary `GOMODCACHE` (asserting zero external dependencies for the core module and exact versions for all selected sub-modules).

Internal modules (`e2e` and `examples`) stay **untagged**.

### How modules resolve each other

| When | `GOWORK` | Sub-modules build against |
|---|---|---|
| Development and PR CI | on (the committed `go.work`) | The core in this working tree |
| `release-bump`, `release-submodules`, `release-verify`, and consumers | `off` | The published core version in their `go.mod` |

A PR may therefore change the core API and update the sub-modules that use it together. Until that core version is published, those sub-modules do not build with `GOWORK=off`; this is expected, and `release-bump` resolves it. Do not edit the core version in a sub-module's `go.mod` by hand.

If a release changes the core API that sub-modules use, always release all of them, not a subset, and tell users to upgrade the core and sub-modules together.

---

## Prerequisites

- Local git identity (`user.name` / `user.email`) configured for this repository.
- `bash`, `curl`, `git`, and Go (`1.26+` for sub-modules; core and `middleware/chi` require `1.24+`).
- Optional: `golangci-lint` (`v2.15.0`) and `govulncheck` (`v1.11.0`) for `make lint` / `make vuln`.

---

## Quick Release Flow

### Step 0: Prepare & Merge the Feature/Fix PR
1. Stamp `CHANGELOG.md` by renaming `## [Unreleased]` to `## [0.3.0] - YYYY-MM-DD`.
2. Run local checks:
   ```bash
   make check
   make lint   # or: make lint GOLANGCI_LINT="$(go env GOPATH)/bin/golangci-lint"
   make fuzz
   ```
3. Push a PR branch, wait for CI to pass, and merge into `main`.

### Step 1: Tag Root & Publish GitHub Release
```bash
make release-root VERSION=v0.3.0
```
This pulls `main` (`--ff-only`), checks `CHANGELOG.md` for `## [0.3.0]`, checks local and remote tags, creates/pushes annotated tag `v0.3.0`, triggers `.github/workflows/release.yml` (which verifies the core module on Go `1.24.x`, extracts notes from `CHANGELOG.md`, and publishes the GitHub Release), and polls `proxy.golang.org` until indexed.

*(Pass `SKIP_CHANGELOG_CHECK=1` only for emergency hotfixes without a `CHANGELOG.md` section, or `PROXY_RETRIES=24` for slower indexing.)*

### Step 2: Bump All Sub-Modules (PR Branch)
```bash
make release-bump VERSION=v0.3.0
```
This creates `chore/release-submodules-v0.3.0` from `main`, runs `go mod edit -require=github.com/bshome19/rateshield@v0.3.0` across all sub-modules, runs `go mod tidy`, `go mod verify`, and `go test -race -shuffle=on -count=1 ./...` against the published core (plus `go build ./...` on `examples`), verifies no `replace` directives exist in published sub-modules, commits, prints the author/committer identity, and pushes the branch.

Open the PR printed by `git push`, wait for CI to turn green, and merge into `main`.

### Step 3: Tag All Published Sub-Modules
```bash
make release-submodules VERSION=v0.3.0
```
This pulls `main`, confirms each published sub-module requires `v0.3.0` with no `replace` directives, tests each one against the published core, creates and pushes `store/redis/v0.3.0` and `middleware/{chi,echo,fiber,gin}/v0.3.0`, and warms `proxy.golang.org`.

*(To tag a subset, override `RELEASE_SUBMODULES="store/redis"`.)*

Do **not** tag `e2e` or `examples`.

### Step 4: Verify Published Modules from `proxy.golang.org`
```bash
make release-verify VERSION=v0.3.0
```
This is read-only and runs in a temporary directory with `GOWORK=off`, strict `GOPROXY=https://proxy.golang.org`, `GOSUMDB=sum.golang.org`, and an isolated `GOMODCACHE`. It verifies that:
- The root module imports all four core packages (`rateshield`, `algorithms`, `middleware`, `store`) at `v0.3.0` with zero external dependencies.
- All modules in `RELEASE_SUBMODULES` resolve, tidy, and compile together with the root module at exactly `v0.3.0`.

*(For a root-only patch, pass `RELEASE_SUBMODULES=""`; for a single sub-module patch, pass `RELEASE_SUBMODULES="store/redis"`. If a newly pushed sub-module returns `not found`, wait 30–60 seconds for proxy indexing and re-run.)*

---

## Consumer Install Commands

```bash
go get github.com/bshome19/rateshield@v0.3.0           # Go 1.24+ (zero deps)
go get github.com/bshome19/rateshield/middleware/chi   # Go 1.24+ (latest)
go get github.com/bshome19/rateshield/store/redis      # Go 1.26+ (latest)
go get github.com/bshome19/rateshield/middleware/echo  # Go 1.26+ (latest)
go get github.com/bshome19/rateshield/middleware/fiber # Go 1.26+ (latest)
go get github.com/bshome19/rateshield/middleware/gin   # Go 1.26+ (latest)
```

---

## Quick Troubleshooting

- **Stale required checks on a PR:** If CI renames or removes a matrix job, update **Settings → Branches / Rulesets** for `main` to remove old check names and add the current ones.
- **`proxy.golang.org` timeout:** Re-run with `PROXY_RETRIES=24` or verify the tag exists remotely (`git ls-remote --tags origin`).
- **Pre-releases (e.g., `v0.3.0-rc.1`):** Supported by both `Makefile` and `.github/workflows/release.yml` (marked `--prerelease` on GitHub and skips the `origin/main` ancestor check).
- **Never move a published tag:** Publish a new patch tag instead of force-pushing an existing tag, because `sum.golang.org` caches tags immutably.
