# Performance tuning

Start with one worker. A Go handler can call Python concurrently with other handlers, but each Python process consumes memory and may start native numerical threads. Measure your actual model before increasing the pool size.

## Measure the local call

From a checkout, activate the Python worker environment, then run the latency benchmark.

```bash
(cd worker/python && uv sync --frozen --python 3.12)
export PATH="$PWD/worker/python/.venv/bin:$PATH"
go test -run '^$' -bench '^BenchmarkLatencyPercentiles$' -benchmem -benchtime=10s ./bench
```

This exercises a small function over a Unix socket. The benchmark checks responses and reports p50, p95 and p99 in microseconds. It excludes model loading. Never extrapolate a recommendation API's capacity from this call.

## Size the pool

1. Load your model once per worker. Cap the number of threads used by numerical libraries and record that setting.
2. Keep the CPU and memory budget fixed. Start with one in-flight call per worker. Increase worker count and the global limit together. Stop when memory or queue time grows faster than useful throughput.
3. Replay the same requests at a fixed arrival rate. Include rejected requests and timeouts. Compare against the original Python output. A response with only one of two required scores is incomplete.
4. Stop one worker and measure the impact on live traffic and time to recover. Check the [failure behavior](../reference/failure-behavior.md) of your version.

The [roadmap](../roadmap.md) describes proposed tests for support tickets and product recommendations.
