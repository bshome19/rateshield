# Releasing `rateshield` (Multi-Module Workflow)

`rateshield` ships a zero-dependency root module plus five independent published sub-modules (`store/redis`, `middleware/chi`, `middleware/echo`, `middleware/fiber`, `middleware/gin`). Because Go requires per-module tags and ignores `replace` directives in transitive dependencies, always release in two PRs:

1. **Feature / Fix PR** → merge → **tag root module first**
2. **Sub-module version bump PR** → merge → **tag all published sub-modules**

Internal modules (`e2e` and `examples`) stay **untagged** with local `replace` directives so PR CI always tests the working tree.

---

## Prerequisites

- Choose the next SemVer version (`VERSION`, e.g., `v0.2.1` for patches or `v0.3.0` for new exported APIs like `store.CircuitState` / `BreakerState()`).
- Ensure `git` uses your personal identity:
  - `user.name="Bishweshwar"`
  - `user.email="bshome19@gmail.com"`

---

## Step 1: Verify Locally

Run from the repository root:

```bash
gofmt -l .

# Core + published sub-modules + e2e
for mod in . store/redis middleware/chi middleware/echo middleware/fiber middleware/gin e2e; do
  echo "==> $mod"
  (cd "$mod" && go mod verify && go vet ./... && go build ./... && go test -race -shuffle=on -count=1 ./...) || exit 1
done

# Examples (build-only)
(cd examples && go mod verify && go vet ./... && go build ./...)

# Confirm zero-alloc hot paths remain 0 B/op, 0 allocs/op
go test -run='^$' -bench=ZeroAlloc -benchmem -benchtime=500ms ./algorithms
```

---

## Step 2: Create a PR Branch, Commit & Push Changes

Because `main` is branch-protected, never commit or push directly to `main`.

```bash
git checkout -b fix/v0.2.1-redis-and-polish
git add -A

git -c user.name="Bishweshwar" -c user.email="bshome19@gmail.com" \
  commit -m "fix: harden Redis swl/tb edge cases, add BreakerState, and polish middleware/CI"

# Verify author and committer identity before pushing
git log -n 1 --format="%h %an <%ae> | %cn <%ce>"

git push -u origin fix/v0.2.1-redis-and-polish
```

Open a PR on GitHub using the link printed by `git push`:
- Wait for all required CI checks to pass (`Code Quality & Security Scan`, `Test & Coverage (Go 1.26.x)`, `Test & Coverage (Go stable)`, and `Test Core Module (Go 1.24.x)`).
- Fix any findings on the same branch, then **merge** the PR into `main`.

---

## Step 3: Pull `main` and Tag the Root Module First

The root tag **must** exist on `origin` before sub-modules can `require` it without `replace` directives.

```bash
VERSION=v0.2.1

git checkout main
git pull origin main
git log -n 3 --oneline

git -c user.name="Bishweshwar" -c user.email="bshome19@gmail.com" \
  tag -a "$VERSION" -m "$VERSION: release summary"

git push origin "$VERSION"
```

*(Confirm `git tag -l` shows `$VERSION` and verify `origin` accepted the tag.)*

---

## Step 4: Bump Sub-Modules & `CHANGELOG.md` in a Second PR

Create a clean release-bump branch from the newly tagged `main`:

```bash
VERSION=v0.2.1
PREV=v0.2.0
TODAY=$(date +%Y-%m-%d)

git checkout -b "chore/release-submodules-$VERSION"
```

1. In each published sub-module `go.mod` (`store/redis`, `middleware/chi`, `middleware/echo`, `middleware/fiber`, `middleware/gin`):
   - Confirm there are **no** `replace` directives.
   - Update `github.com/bshome19/rateshield $PREV` → `github.com/bshome19/rateshield $VERSION`.
2. In internal modules (`e2e/go.mod`, `examples/go.mod`):
   - Update `github.com/bshome19/rateshield $PREV` → `github.com/bshome19/rateshield $VERSION`.
   - **Keep** their local `replace` directives pointing at `..`, `../store/redis`, and `../middleware/*`.
3. In `CHANGELOG.md`, change `## [Unreleased]` to `## [0.2.1] - <YYYY-MM-DD>`.

Tidy, verify, and test every sub-module against the published root tag:

```bash
for mod in store/redis middleware/chi middleware/echo middleware/fiber middleware/gin e2e; do
  echo "==> $mod"
  (cd "$mod" && go mod tidy && go mod verify && go test -race -shuffle=on -count=1 ./...) || exit 1
done

(cd examples && go mod tidy && go mod verify && go build ./...)
```

*(If `proxy.golang.org` has not indexed the brand-new root tag yet, wait ~30s or temporarily prefix `GOPRIVATE=github.com/bshome19/rateshield` during `go mod tidy`.)*

Commit and push the bump PR branch:

```bash
git add -A
git -c user.name="Bishweshwar" -c user.email="bshome19@gmail.com" \
  commit -m "chore(release): require rateshield $VERSION across sub-modules"
git log -n 1 --format="%h %an <%ae> | %cn <%ce>"
git push -u origin "chore/release-submodules-$VERSION"
```

Open the PR, wait for CI to turn green, and **merge** it into `main`.

---

## Step 5: Pull `main` and Tag All Published Sub-Modules

Only tag sub-modules **after** the bump PR is merged into `main` so tags sit on `main` and contain no `replace` directives.

```bash
VERSION=v0.2.1

git checkout main
git pull origin main
git log -n 3 --oneline

for mod in store/redis middleware/chi middleware/echo middleware/fiber middleware/gin; do
  git -c user.name="Bishweshwar" -c user.email="bshome19@gmail.com" \
    tag -a "$mod/$VERSION" -m "$mod $VERSION"
done

git push origin \
  "store/redis/$VERSION" \
  "middleware/chi/$VERSION" \
  "middleware/echo/$VERSION" \
  "middleware/fiber/$VERSION" \
  "middleware/gin/$VERSION"

git tag -l
```

Do **not** tag `e2e` or `examples`.

---

## Step 6: Consumer Install Commands

Replace `v0.2.1` with the version you just published:

```bash
go get github.com/bshome19/rateshield@v0.2.1                  # Go 1.24+ (zero deps)
go get github.com/bshome19/rateshield/middleware/chi@v0.2.1   # Go 1.24+
go get github.com/bshome19/rateshield/store/redis@v0.2.1      # Go 1.26+
go get github.com/bshome19/rateshield/middleware/echo@v0.2.1  # Go 1.26+
go get github.com/bshome19/rateshield/middleware/fiber@v0.2.1 # Go 1.26+
go get github.com/bshome19/rateshield/middleware/gin@v0.2.1   # Go 1.26+
```

---

## Quick Troubleshooting

- **Stale required checks on a PR:** If CI renames or removes a matrix job, update **Settings → Branches / Rulesets** for `main` to remove old check names and add the current ones.
- **`go mod tidy` fails with `unknown revision`:** Confirm you pushed the root tag (`git ls-remote --tags origin`) and wait briefly for `proxy.golang.org` to index it.
- **`e2e` or `examples` complains `updates to go.mod needed`:** Sub-module `require` bumps propagate through MVS; run `go mod tidy` inside `e2e/` and `examples/` too (Step 4 already includes this).
- **Never move a published tag:** If a bug slips into a release, publish a new patch tag (`v0.2.2`) rather than force-pushing an existing tag, because the Go checksum database (`sum.golang.org`) caches tags immutably.
