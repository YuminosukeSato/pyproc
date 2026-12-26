# Changelog

All notable changes to pyproc will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.0] - Release candidate

### Candidate scope

- Align the Go CLI and Python distribution at 1.0.0, document the public surface and add [upgrade and rollback checks](docs/compatibility/upgrade.md).
- Build and test installed workers with Go on CPython 3.9 through 3.15. Require the compatibility workflow before publishing the tested package.
- Honor worker CLI socket and logging options and run guarded scripts with sibling imports.

Publication requires a reviewed main-branch commit, deployment evidence, security audit and a verified PyPI trusted publisher.

## [0.11.0] - Release candidate

### Added

- Exercise partial and total worker loss, verify readiness, inspect child and socket cleanup and check known answers from the replacement generation.
- Document [application-managed recovery and rollback](docs/guides/recovery.md), including how to handle an uncertain call outcome.

### Fixed

- Correct operations guidance about worker restarts, health checks and shutdown deadlines.

## [0.10.0] - Release candidate

### Added

- Replay concurrent ticket classification and product ranking against a local pyproc pool and warmed FastAPI workers. Compare the same predictions to direct Python references.
- Record request outcomes, individual model errors and scheduled-arrival latency. Fail incomplete or invalid measurements.
- Document the [pilot and remaining production trials](docs/guides/inference.md).

## [0.9.0] - Release candidate

The Go CLI and module target v0.9.0. Use the 0.2.0 worker source from
the v0.8.0 tag if the package index still serves an older version.

### Added

- Snapshot the public Go declarations and configuration tags for compatibility review.
- Test real Go and Python calls, ordered batches, deadline handling, errors and framed codec round trips.
- Describe deployment trade-offs and proposed inference and recovery trials in the [roadmap](docs/roadmap.md).

### Fixed

- Verify benchmark responses and compute percentiles from ordered samples.
  Discard historical latency comparisons that used unsorted samples.
- Clarify worker installation constraints and application-managed recovery.

## [0.8.0] - 2026-12-24

Released together with pyproc-worker 0.2.0. Update both sides.

### Upgrade notes

- Go 1.26 or later is required, because the fixed `golang.org/x/net` needs it.
- `pyproc-worker` depends on `msgspec` instead of `orjson`. If you set the codec to `orjson`, install `pyproc-worker[orjson]`.
- `PYPROC_*` environment variables now take effect in `LoadConfig`. Check the values your deployments already set.
- A worker does not start if something other than a socket exists at its socket path, or if a stale socket there cannot be removed.
- `SecureListener.Accept` and `HMACListener.Accept` skip rejected clients instead of returning an error.
- `pyproc init` no longer has `--with-docker` and `--with-k8s`. Their templates never existed, so both flags always failed.

### Security

- Verify that the process behind a worker socket is the worker that pyproc started, at startup and on every new connection
- Reject symlinked or foreign socket directories, and never delete anything that is not a socket
- Enforce the 10 MiB frame limit in the Python worker, and reject truncated frames
- Create worker sockets without access for other users, whatever the umask
- Fix a panic on frames whose length is smaller than their header
- Keep a client that does not complete the HMAC handshake from blocking other clients
- Upgrade Go modules with 13 known vulnerabilities that pyproc could reach, and check for new ones in CI
- Stop using `orjson` by default, because its releases up to 3.13.0 have unfixed memory safety advisories
- Run CI with read-only tokens and actions pinned to commits

### Added
- Durations in the configuration accept Go syntax such as `1m30s`

### Changed
- The Python worker answers a response above 10 MiB with an error instead of losing the connection

### Fixed
- Cancelling the context of a finished call could break the next call
- `Pool.Call` could block past its deadline when a worker stopped reading
- Busy external workers were marked unhealthy after a few health checks
- Worker startup kept waiting after the worker process had already exited
- `PYPROC_*` environment variables were ignored
- `pyproc init` and `pyproc scaffold` generated code that did not compile

## [0.7.0] - 2026-02-06

### Added
- `PoolConfig.MaxInFlightPerWorker` to cap in-flight requests per worker (default: 1)

### Changed
- `MaxInFlight` now limits total concurrent requests across the pool
- Dispatch now enforces per-worker serialization to prevent head-of-line blocking

### Fixed
- Data race when `Pool.Call` and `Pool.Shutdown` run concurrently

## [0.1.0] - 2025-08-15

### Added

#### Core Features
- **Worker Pool Implementation** - Production-ready pool with round-robin load balancing
- **Process Management** - Robust worker lifecycle management with automatic restarts
- **Connection Pooling** - Persistent connections for improved performance
- **Health Monitoring** - Periodic health checks with automatic recovery
- **Backpressure Control** - Semaphore-based request limiting to prevent overload

#### API
- `NewPool()` - Create and configure worker pools
- `Pool.Start()` - Initialize all workers in the pool
- `Pool.Call()` - Execute Python functions with automatic load balancing
- `Pool.Shutdown()` - Graceful shutdown with resource cleanup
- `Pool.Health()` - Get current health status of all workers

#### Protocol
- JSON-RPC style messaging over Unix Domain Sockets
- 4-byte length header framing for reliable message boundaries
- Request/Response correlation with unique IDs
- Error propagation from Python to Go

#### Python Worker
- `@expose` decorator for function registration
- Automatic health endpoint
- Structured logging support
- Graceful shutdown handling

#### Documentation
- Comprehensive README with quick start guide
- Architecture design document (docs/design.md)
- Operations guide (docs/ops.md)
- Security best practices (docs/security.md)

#### Testing
- Unit tests for all core components
- Integration tests for Go-Python communication
- Pool functionality tests with TDD approach
- Benchmark suite for performance validation

#### Benchmarks
- Single worker vs pool performance comparison
- Parallel request handling benchmarks
- Latency percentile measurements (p50, p95, p99)
- Throughput testing with various payload sizes

#### DevOps
- GitHub Actions CI/CD pipeline
- golangci-lint configuration
- Makefile with common tasks (demo, test, bench, lint)
- Apache 2.0 license

### Performance
- Single worker: ~4,000 req/s
- 4 workers: ~15,000 req/s
- 8 workers: ~22,000 req/s
- Latency p50: 45μs, p95: 89μs, p99: 125μs

### Known Issues
- Workers may take time to stabilize on startup
- Socket cleanup may leave stale files on ungraceful shutdown
- Python GIL still limits single worker performance

### Contributors
- [@YuminosukeSato](https://github.com/YuminosukeSato)

---

## Roadmap

### [0.2.0] - Performance Improvements
- MessagePack protocol support
- Batch request processing
- Metrics collection and export
- Worker recycling after N requests

### [0.3.0] - Advanced Features
- Streaming support
- Bidirectional communication
- Request cancellation
- Circuit breaker pattern

### [0.4.0] - gRPC Support
- gRPC over Unix Domain Sockets
- Protocol buffer schemas
- Service discovery
- Advanced load balancing

### [0.5.0] - Arrow Integration
- Apache Arrow for zero-copy data transfer
- Large dataset optimization
- NumPy/Pandas integration
- Columnar data support

---

## Migration Guide

### From Development to v0.1.0

If you were using the pre-release version, update your code:

#### Before (single worker):
```go
worker := pyproc.NewWorker(cfg, nil)
worker.Start(ctx)
```

#### After (with pool):
```go
pool, _ := pyproc.NewPool(pyproc.PoolOptions{
    Config: pyproc.PoolConfig{
        Workers:              4,
        MaxInFlight:          10,
        MaxInFlightPerWorker: 1,
    },
    WorkerConfig: cfg,
}, nil)
pool.Start(ctx)
```

### Python Worker Updates

No changes required for Python workers. The `@expose` decorator and worker API remain the same.

---

## Acknowledgments

Thanks to all contributors and early adopters who provided valuable feedback to shape this release.

Special thanks to the Go and Python communities for the excellent libraries and tools that make pyproc possible.

[Unreleased]: https://github.com/YuminosukeSato/pyproc/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/YuminosukeSato/pyproc/releases/tag/v0.1.0
