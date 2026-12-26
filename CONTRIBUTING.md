# Contributing to rateshield

Bug reports, fixes and documentation improvements are welcome. For a new feature or a change to the public API, please open an issue first, so we can agree on it before you write the code.

Found a security problem? Follow the [security policy](SECURITY.md) instead of opening an issue.

## Setting up

You need Go 1.26 or newer, and Docker for the Redis tests.

```bash
git clone https://github.com/bshome19/rateshield.git
cd rateshield
make test
```

The repository holds several Go modules: the core, `store/redis`, and one for each framework in `middleware/`. The committed `go.work` makes them all use your local code, so one pull request can change the core and the modules that depend on it.

## Before you open a pull request

```bash
make check
```

This checks formatting, runs `go vet`, builds every module and runs all tests with the race detector. CI also runs:

| Command | What it does | Needs |
| :--- | :--- | :--- |
| `make lint` | Runs the linters | [golangci-lint](https://golangci-lint.run/docs/welcome/install/local/) v2.15.0 |
| `make test-redis` | Tests against real Redis, standalone and cluster | Docker |
| `make vuln` | Checks dependencies for known vulnerabilities | |

Run `make test-redis` if you change `store/redis`, and `make bench` if you change an algorithm or the in-memory store.

## Guidelines

- **Add a test** that fails without your change.
- **Keep the core module free of dependencies**, and working on Go 1.24. Anything that needs another package belongs in a sub-module.
- **Keep the stores consistent.** A change to an algorithm usually has to be made in both the in-memory store and the Redis script.
- **Update the docs** and add a line under `## [Unreleased]` in the [changelog](CHANGELOG.md) if users will notice the change. Create that section if it isn't there, and mark breaking changes with **Breaking:**.
- **Don't edit the `rateshield` version** in a sub-module's `go.mod`. The [release process](docs/releasing.md) does that.

By contributing, you agree that your work is released under the [MIT License](LICENSE).
