---
title: Recovering a managed pool
description: Detect worker loss, bound calls, and verify a replacement pool before resuming traffic.
---

# Recovering a managed pool

A managed pool can return readiness HTTP 200 with only one worker left. Compare
`pool.Health().HealthyWorkers` with the configured count and monitor call errors
and deadlines separately. A process can be running while its Python code is stuck.
The application owns pool replacement.

## Run the local drill

Run from the repository root with Go 1.26, uv, Python 3.12 and permission to
create Unix sockets. The race test also requires a C compiler.

```bash
uv run --project worker/python --locked go run ./examples/recovery
uv run --project worker/python --locked go test -race -count=1 ./examples/recovery
```

The command starts a fresh pair of managed workers for each scenario. It writes
the embedded test fixture and sockets into a private temporary directory. A local
marker makes the fixture exit with status 75 during a call. The single-worker
scenario sends one such call and the all-worker scenario sends two concurrently.
Each worker exits itself. The drill accepts no target PID or external socket.
Keep this fixture out of production.

Expect worker exit messages on stderr. A successful run emits two JSON lines on
stdout. Preserve stdout, stderr and the exit status together. A failed check
stops the command with a nonzero status, so a partial file cannot establish
success. Each probe uses a 150 ms context. Cancellation, a call taking over
200 ms, a successful fault call or a wrong result fails the drill.

| Workers lost | Healthy count after detection | Readiness | Next call |
| --- | --- | --- | --- |
| One | 1 of 2 | 200 | Verified result from a surviving PID |
| Both | 0 of 2 | 503 | Explicit error before deadline |

The pool checks health every second. The drill samples health and the public
readiness handler every 250 ms after the fault calls return. It requires the
expected loss within three seconds. It then makes the next call shown above,
shuts down the initial pool and starts a new one. Both warm-ups check one answer
from each distinct worker PID, including the request ID, doubled integer and
generation set when the process started. The new pool must also report two
healthy workers and readiness 200.

## Read the timing evidence

The timer starts immediately before Go dispatches the fault calls. All offsets
use Go's monotonic clock in microseconds. The actual OS process exit may occur
later. The drill uses the observed health count to detect loss.

| Field | Interpretation |
| --- | --- |
| `observations` | Sampled time offsets, healthy counts and HTTP status codes |
| `max_fault_call_us`, `probe_us` | Longest fault call and duration of the next call |
| `detected_us` | First sample showing the expected loss |
| `rebuild_started_us` | Time before the application begins shutdown |
| `warmed_us` | Time through verified replacement warm-up, including detection and shutdown |

Subtract `rebuild_started_us` from `warmed_us` for the replacement work alone.
In one local Linux amd64 run against Go library commit `f2fd306` and
pyproc-worker 0.2.0, using Go 1.26.12 and Python 3.12.14, the drill recorded
the following observations.

| Workers lost | Longest fault call | Detected | Rebuild started | Replacement verified |
| --- | ---: | ---: | ---: | ---: |
| One | 816 µs | 1,001,461 µs | 1,001,898 µs | 1,319,126 µs |
| Both | 955 µs | 1,001,783 µs | 1,001,802 µs | 1,305,362 µs |

These observations describe a short synthetic drill on one host. They give no
production recovery or capacity guarantee.

## Recreate or roll back a pool

1. Stop admitting work to the affected pool. Bound outstanding calls with
   deadlines. Return an explicit error or a clearly marked fallback while
   unavailable. Record accepted work by request ID and generation. A broken
   connection can leave the outcome of a write unknown, so reconcile the
   record before retrying it.
2. Drain calls and invoke `Shutdown`. Use a separate 30-second watchdog because
   the current implementation can wait beyond its context deadline. On timeout,
   keep admission closed, preserve diagnostics and have the supervisor stop
   only the owned deployment. Check for remaining children and stale sockets.
3. Create a fresh pool and socket paths. Pass a lifetime context to `Start`.
   Load the intended model and verify versioned, known-answer probes on every
   worker. Confirm the full worker count and inspect timeouts and error rates
   before reopening traffic.
4. If validation fails during an update, keep traffic gated. Drain and stop the
   candidate, restore the previous pinned application, worker, configuration
   and model together and repeat the same checks against that version's
   reference outputs. Reject late results from older generations. Reconcile
   accepted IDs before resuming queued jobs.

## What remains untested

The local drill covers parts of F2 and F4 only. It intervenes immediately after
the diagnostic call. It omits the 30-second intervention delay, sustained
traffic, independent exit timestamps, resource accounting, business-level
reconciliation, three consecutive ten-second recovery windows and the following
minute of monitoring. No formal trial passes on this evidence.

F1 needs 180 seconds of observation without intervention. F3 needs suspended
workers and delayed calls. F5 needs an actual upgrade and rollback between
pinned versions. F6 needs batch checkpoint and replay checks during a failure.
The six-hour P6 soak and comparisons with other serving methods remain separate
experiments.
