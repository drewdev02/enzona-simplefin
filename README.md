# enzona-simplefin

A lightweight Go CLI and HTTP server that wraps EnZona's OAuth2 + card balance/operations API and exposes it as a **[SimpleFIN](https://www.simplefin.org/)** Bridge (`v1` and `v2`) for personal finance tools such as Actual Budget, Sure, or custom scripts.

## What is SimpleFIN?

[SimpleFIN](https://www.simplefin.org/) (*Simple Financial Interchange*) is an open, read-only protocol for sharing financial account balances and transactions with personal finance apps without handing over your banking credentials (described on the site as *"RSS for financial information"*). Apps exchange a one-time **Setup Token** (`POST /claim/{token}`) for a persistent **Access URL** using HTTP Basic Auth and read account data via `GET /accounts` — see the [SimpleFIN Protocol specification](https://www.simplefin.org/protocol.html). `enzona-simplefin` implements this server locally for EnZona so compatible apps can sync your cards directly.

## Features

- **EnZona OAuth2 PKCE + Refresh**: Interactive login (`auth login`) with automatic single-flight token refresh on `401` and transient `500` retries.
- **SimpleFIN Protocol v1 & v2**:
  - `POST /claim/{token}` — exchanges a one-time Setup Token for a persistent HTTP Basic `Access URL`.
  - `GET /info` — advertises supported protocol versions (`1.0`, `2.0`).
  - `GET /accounts` — supports `balances-only=1`, `start-date`, `end-date`, `account` filtering, and `?version=2` (`connections` + `errlist`).
- **Local History Cache**: Deduplicates EnZona `lastOperations` snapshots with deterministic transaction IDs in a `0600` atomic JSON state file so history accumulates across syncs.
- **Zero External Dependencies**: Pure Go standard library for fast cross-compilation (`GOOS=linux GOARCH=arm64`, etc.).

## Quick Start

```bash
# Build
go build ./cmd/enzona-simplefin

# 1. Authenticate with EnZona
./enzona-simplefin auth login

# 2. Generate a one-time SimpleFIN Setup Token (Base64)
./enzona-simplefin token create --label "Actual Budget" --public-url "http://127.0.0.1:8080"

# 3. Start the SimpleFIN server
./enzona-simplefin serve --listen 127.0.0.1:8080 --public-url "http://127.0.0.1:8080"
```

If EnZona sits behind a browser proxy/VPN or experiences slow TLS handshakes, pass `--proxy`, `--http1`, or `--tls-timeout` (or set `HTTPS_PROXY`, `ENZONA_PROXY`, `ENZONA_HTTP1=1`, `ENZONA_TLS_TIMEOUT=45s`).

## Tests

```bash
go test ./...
```
