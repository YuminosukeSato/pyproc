# Benchmarks

Run local process benchmarks from the repository root with a supported Python worker on PATH.

```bash
(cd worker/python && uv sync --frozen --python 3.12)
export PATH="$PWD/worker/python/.venv/bin:$PATH"
go test -run '^$' -bench '^BenchmarkLatencyPercentiles$' -benchtime=10s -benchmem ./bench
```

The latency benchmark checks each response from the example worker. It sorts the samples and reports nearest-rank p50, p95 and p99 in microseconds. The CI job rejects invalid runs and warns when p50 reaches 100 microseconds or p99 reaches 500 microseconds.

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
