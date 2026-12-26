# Benchmarks

Run local process benchmarks from the repository root with a supported Python worker on PATH.

```bash
(cd worker/python && uv sync --frozen --python 3.12)
export PATH="$PWD/worker/python/.venv/bin:$PATH"
go test -run '^$' -bench '^BenchmarkLatencyPercentiles$' -benchtime=10s -benchmem ./bench
```

The latency benchmark checks each response from the example worker. It sorts the samples and reports nearest-rank p50, p95 and p99 in microseconds. The CI job rejects invalid runs and warns when p50 reaches 100 microseconds or p99 reaches 500 microseconds.

## Check the v0.9.0 measurement change

These 100-iteration runs used Linux amd64, a four-vCPU quota and 16 GiB of memory, Go 1.26.12 and the example worker on Python 3.12. Reproduce them on the v0.8.0 source and the candidate with the same environment.

```bash
go test -count=1 -run '^$' -bench '^(BenchmarkWorker|BenchmarkLatencyPercentiles|BenchmarkPoolLatency)$' -benchtime=100x ./bench
```

| Benchmark | Before, v0.8.0 | After the measurement fix |
| --- | --- | --- |
| Worker | 163,896 ns/op | 84,312 ns/op, 11,861 verified requests/s |
| LatencyPercentiles | Failed because `echo` was missing | p50 100.5 µs, p95 165.9 µs, p99 475.1 µs, 8,526 requests/s |
| PoolLatency | Invalid sample order, p95 161 µs and p99 109 µs | p50 88.88 µs, p95 202.1 µs, p99 356.3 µs, 9,435 requests/s |

The old run failed overall. The operations, timing boundaries and response checks changed, so these numbers cannot establish a speedup. A separate ten-second candidate run recorded p50 74.16 µs and p99 340.2 µs on 140,092 calls. Use a fresh run on your hardware for sizing.

## Select the right measurement

| Benchmark | Scope |
| --- | --- |
| BenchmarkPool and BenchmarkPoolParallel | Calls to a small example function at different worker counts |
| BenchmarkConcurrentRequests | Concurrent callers sharing a pool |
| BenchmarkPayloadSize | Round trips with integer arrays |
| BenchmarkCodecs | Local serialization and deserialization, excluding IPC |
| BenchmarkTypedAPI | Generic typed calls over the default protocol |

Record CPU and memory limits, worker count, operating system, interpreter and Go versions with the results. Do not reuse old percentile results produced before the sorting fix. A small function that doubles an integer cannot establish production ML throughput.

The older RPC and tracing experiments have separate prerequisites and are outside the validated latency job. The [roadmap](../docs/roadmap.md) describes the evidence needed for a comparison with other libraries.
