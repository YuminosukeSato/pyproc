# Inference load pilot

Run the commands below **from `bench/inference`** on Linux with Go 1.26, CPython 3.12 and uv. Use an isolated network and only trusted, locally generated model files. Loading a joblib file can execute code. Workers import this checkout of `worker/python`. The pilot keeps its Python environment separate from the worker package.

```bash
uv venv --python 3.12 /tmp/inference-venv
source /tmp/inference-venv/bin/activate
uv pip install -r requirements.txt
go test -race .
python pilot.py /tmp/inference-smoke
```

Each output directory must be new. The smoke command builds a CGO-disabled binary and runs all four A/B × P/H combinations sequentially with two Python processes and 100 requests per combination. Use `--full` for 50,000 training examples and a full pass over 10,000 examples at 100 requests/s per combination. Use `--workers` to vary parallelism or `--models 1` for the first model only. The pilot runs client and server on one host, so use it to check the harness. Preserve failures and invalid runs.

## Generate fixtures and run separate processes

```bash
CGO_ENABLED=0 go build -o /tmp/inference .
python models.py A /tmp/tickets
python models.py B /tmp/products --candidates 50
GOMAXPROCS=8 /tmp/inference serve -adapter P -workers 8 -limit 256 \
  -data /tmp/tickets -listen 127.0.0.1:8080
```

After the server logs `ready`, use a separate terminal. Transfer the binary, manifest and rows to the load host for remote replay. Bind the server to an isolated interface and pass its URL to `run` with `-url http://HOST:8080/`. Stop the server with SIGTERM between independent trials.

```bash
/tmp/inference run -data /tmp/tickets -out /tmp/verify-P-A \
  -plan 100x100 -verify -seed 101
/tmp/inference run -data /tmp/tickets -out /tmp/P3-P-A \
  -plan 500x120,500x600,1000x300,500x300 -seed 101
```

- A uses five tenants with overlapping ticket numbers and a 70/25/5 mix of 512/2,048/8,192-byte texts. Independent TF-IDF and logistic regression pipelines predict eight categories and three priorities.
- B has 5,000 synthetic users and 10,000 products. Each worker joins 16 features per user and 16 per product and applies two histogram gradient boosting classifiers. The Go API averages the probabilities and breaks ties by ascending product ID. Generate separate fixtures for 10, 50 and 200 candidates.
- D runs the same Python scoring functions directly. The manifest records the SHA-256 of the model and rows, and aggregate direct reference time in nanoseconds including ranking. Generation uses seed 42. Freeze and share one fixture per workload and candidate count across adapters. Training and evaluation are reproducible workload simulations. Classification quality has no business interpretation.
- P uses a pyproc JSON pool over private Unix sockets with W slots, one per worker, and one-second health checks. H starts W FastAPI/Uvicorn processes on separate loopback ports with persistent connections. A Go caller leases a port for each call. Each Python event loop executes its model synchronously. Both paths preload two models and set OpenMP, OpenBLAS and MKL thread counts to one.
- Both endpoints require correct startup predictions from every process. Startup time in the server log spans worker launch through these checks. A single POST fans out with a shared 150 ms deadline. Saturation returns 429 immediately. Missing results route tickets to review or recommendations to a fixed popular list. No automatic application retry is enabled.

## Trial recipes

Use a fresh server and cgroup for each trial. Pin CPU and memory externally, including all Python children. Use M8 with 8 vCPU, 16 GiB, `GOMAXPROCS=8`, 256 admissions, or M16 with 16 vCPU, 32 GiB, `GOMAXPROCS=16`, 512 admissions. Repeat with seeds 101, 102, 103, rotate adapter order and preserve paired inputs. The client runs open loop and keeps its HTTP/1.1 connections across phases. Each `RPSxSECONDS` pair gets its own summary. Keep the first 120-second warmup phase separate.

| Case | Procedure for M8 at W=8 unless varied |
| --- | --- |
| V0 | Use the verification command above. It requires one complete permutation and a 100% success rate. |
| P1 | Start a fresh server ten times. Record every startup time, median, maximum and external peak memory. |
| P2 | For W=1,2,4,8,16 try rates 10,50,125,250,500,1000,2000,4000,8000 with `-plan 10x120,10x180` (substitute the rate in both phases). Stop at the first failed level. Refine and reconfirm the passing rate for 600 seconds per the protocol. |
| P3 | Use the four-phase example above. |
| P4 | Use `-plan 500x120,500x300,2000x30,500x300`. |
| P5 | Add `-batch-after 240s -batch-for 600s` to the server and use `-plan 500x120,500x900`. The delay starts at the first POST. History workers use distinct IDs, replay 100-row windows in a loop with at most floor(W/4) simultaneous calls, verify results and log completed windows. Requires W ≥ 4. |
| P7 | Set `-models 1` or `-models 2` on both processes. Use `-plan 500x120,500x300` for each fixture. |

## Reading the evidence

`requests.jsonl` preserves IDs, fixture indices, zero-based phase, scheduled, dispatch and completion Unix times, elapsed nanoseconds, payload byte sizes, HTTP status, primary outcome and integrity flag. Sent means dispatched to the HTTP client. Python start and end times use its own monotonic clock. Go call time includes waiting for a slot and transport. Never sum concurrent call latencies. The client measures from planned arrival to receipt of the full response body with its local monotonic clock.

`summary.json` reports one row per phase. `AllMS`, `SuccessMS` and `DispatchLagMS` contain nearest-rank p50, p95 and p99 after sorting. Missing responses and unsent requests count as 1,000 ms in the all-request distribution and set `LowerBound`. Empty distributions are null. Only complete, correct 2xx responses within 200 ms count once. IDs, tenant, ticket, user, version, labels and top-ten order must match. Score tolerance is absolute 0.00001. Goodput divides successes by scheduled seconds and success percentage uses **all planned requests**.

The client exits nonzero for incomplete measurement, unsent requests, dispatch p99 over 2 ms, even one missing response, or integrity errors. Integrity errors abort replay, leaving the incomplete phase invalid. The `-verify` mode also fails any missed success. A zero exit during ordinary load only confirms measurement validity. Evaluate normal and peak criteria separately, including fallback rate, memory and integrity checks. Report each trial and its range across repetitions. Do not average p99 values.

## Investigate incomplete replays

Run reconciliation even if the load command failed. Keep the original results directory unchanged.

```bash
/tmp/inference reconcile -dir /tmp/verify-P-A > /tmp/verify-P-A.reconciliation.json
```

This reads `Seed` and each phase's `Planned` count from `summary.json`. Sequence numbers start at 1 and continue across phases. The check accepts out-of-order completions in `requests.jsonl`. It reports missing records, duplicate or unexpected IDs, wrong phases, unsent requests, lost responses and integrity failures. A nonzero exit preserves the JSON report for any of these issues or an already invalid phase. The totals count raw records, including duplicates. A completed HTTP error, fallback or late response still misses the success target.

Use `Stage` and `Failure` together. A dispatch failure occurred before calling the HTTP client. A failure awaiting response headers can include a connection error. A body failure occurred after headers arrived. Earlier logs may only identify a generic response failure. A missing record alone cannot establish whether the server accepted that request.

For a diagnostic trial, add `-trace /tmp/verify-P-A.server.jsonl` to `serve` with a fresh file path. Look up each affected ID in that file. The Go handler records acceptance, the start and end of each model call, and the response write without the payload. A handler write does not establish receipt by the load host. A Go call ending does not establish that Python stopped. Trace writes add work, so label traced trials separately. The original single loss in the early pilot remains unexplained.

## Limits

This pilot covers D, P and H. It does not implement E, G, R or S, the durable acceptance ledger, batch restart, fault injection or recovery verification. Collect cgroup, CPU, memory, sender capacity and thread evidence separately. Each completed API response preserves model call durations, including the failure class on a fallback. Successful calls include per-worker timings, while post-timeout work and internal slot waits need additional instrumentation. The runner does not automate the P2 search, enforce machine budgets, validate an isolated load generator, or establish any release or adoption verdict.
