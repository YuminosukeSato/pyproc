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

| CPython | Worker 0.2.0 at v0.8.0 | Worker 1.0.0 candidate |
| --- | --- | --- |
| 3.9–3.12 | Installable | Installed worker and Go contract tests |
| 3.13–3.15 | Outside package range | Installed worker and Go contract tests |
| Earlier than 3.9 or later than 3.15 | Outside package range | Outside package range |

The 1.0.0 candidate declares `>=3.9,<3.16`. Local package and integration checks used Linux amd64. Test each later interpreter before extending the range. Use Python versions that receive security updates in production. Worker compatibility does not guarantee that every third-party model or native extension has a compatible wheel.

See [upgrade and rollback](upgrade.md) for tested pairs and outstanding checks. The platform table below describes project targets. Linux amd64 is the platform exercised by the candidate's seven-version CI matrix.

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

The compatibility workflow builds the source distribution and wheel, installs the wheel with locked dependencies on CPython 3.9 through 3.15, and runs isolated Python tests and the Go integration suite with the race detector.

From a checkout with Python 3.12 available, run the public contract tests locally.

```bash
uv run --project worker/python --python 3.12 --locked go test -race -count=1 ./integration
```
