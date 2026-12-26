# Security policy

## Reporting a vulnerability

Please don't open a public issue. [Report it privately on GitHub](https://github.com/bshome19/rateshield/security/advisories/new) instead, with:

- the version of `rateshield` and of any sub-module you use
- what an attacker can do
- the smallest example that shows it

We aim to reply within 7 days. Once a fix is released, we publish an advisory and credit you, unless you'd rather not be named.

## Supported versions

Until v1.0.0, only the latest release gets security fixes. They are listed in the [changelog](CHANGELOG.md).

## What counts

Examples of security problems:

- a client getting around a limit, for example by faking its IP address when proxies are configured as documented
- one client using up another client's limit
- a request that crashes the application, or makes memory grow without bound despite `MaxEntries`

These are documented behavior, not vulnerabilities:

- `FailOpen`, the default, lets requests through when the store fails. Use `FailClosed` for login and payment endpoints.
- During Redis failover, each server counts separately, so a client can get some extra requests.
- Trusting a header that clients can set themselves. See [Running behind a proxy](README.md#running-behind-a-proxy).

If you aren't sure, report it privately.
