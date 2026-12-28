---
title: Support Matrix - pyproc
description: Supported Go, Python, and OS versions for pyproc
keywords: compatibility, support matrix, go, python, os, container
---

# Support Matrix

A list of runtimes, operating systems, and container configurations officially supported by pyproc.

## Go

| Version | Status | Notes |
|---------|--------|-------|
| 1.26 | Current (minimum) | go.mod minimum: 1.26.0 |
| 1.25 and earlier | Unsupported | No longer receives security updates |

Go 1.26 is the current minimum version specified in go.mod. The security fixes in `golang.org/x/net` require it, and older Go releases no longer receive security updates.

## Python

| Version | Status | Notes |
|---------|--------|-------|
| 3.12 | Supported | |
| 3.11 | Supported | |
| 3.10 | Supported | |
| 3.9 | Supported | Minimum supported version |
| 3.8 and earlier | Unsupported | EOL |
| 3.13–3.15 | Experimental source probes | Outside the installable range for 0.2.0 |

The `requires-python` field in pyproc-worker is defined as `>=3.9,<3.13`.
The source probes bypass package installation. Support requires installation and dependency checks as well.

## OS / Architecture

| OS | Architecture | Status |
|----|-------------|--------|
| Linux | amd64 | Supported |
| Linux | arm64 | Supported |
| macOS | amd64 (Intel) | Supported |
| macOS | arm64 (Apple Silicon) | Supported |
| Windows | All | Unsupported |

Windows is unsupported because pyproc relies on Unix Domain Socket (UDS) for IPC.
Windows AF_UNIX support is limited and cannot be guaranteed to work reliably.

## Container

pyproc assumes a single-container pattern.
The Go process and Python workers run within the same Pod and share a UDS.

| Pattern | Status | Notes |
|---------|--------|-------|
| Same Pod / emptyDir sharing | Supported | Recommended configuration |
| Sidecar configuration | Supported | Share socket via emptyDir |
| Separate Pod / network | Unsupported | UDS is local-only communication |

See [Kubernetes Deployment](../deployment/kubernetes.md) for details.

## CI Test Matrix

The following combinations are validated in CI.

### Go

- OS: ubuntu-latest
- Go: Version specified in go.mod (1.26.0)
- Tasks: test, lint, build

### Python

- OS: ubuntu-latest
- Python: Version managed by uv
- Tasks: ruff check, ruff format, ty check, pytest

### Benchmark

- OS: ubuntu-latest
- Runs in Go + Python (uv) environment
- Advisory latency targets for a small call are p50 below 100 µs and p99 below 500 µs. Invalid measurements fail the benchmark job.

### Go and Python contracts

The compatibility workflow installs the locked worker on CPython 3.9 through 3.12 and exercises Python tests and the Go integration suite with the race detector. It also probes newer interpreters from source. Probe results are informational.

From a checkout with Python 3.12 available, run the public contract tests locally.

```bash
uv run --project worker/python --python 3.12 --locked go test -race -count=1 ./integration
```
