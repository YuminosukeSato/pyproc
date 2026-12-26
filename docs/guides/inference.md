# Compare concurrent inference paths

Start with a business question. At the busiest time of day, how many requests per second get every prediction right within 200 ms? Count a ticket sent to manual review or an unpersonalized page as a missed prediction, even when the API returns HTTP 200.

## Run a local comparison

Use a Linux checkout that includes `bench/inference`, Go 1.26, uv and Python 3.12. The pilot generates synthetic training and evaluation data. Only load model files you generated yourself. Loading an untrusted joblib file can execute code.

```bash
cd bench/inference
uv venv --python 3.12 /tmp/inference-venv
source /tmp/inference-venv/bin/activate
uv pip install -r requirements.txt
python pilot.py /tmp/inference-smoke
```

Choose a fresh output directory for every attempt. Add `--full` for 50,000 training examples and 10,000 requests per combination. Use `--workers 1` to measure the single-worker baseline. Use `--models 1` to measure concurrency across requests without the second prediction per request.

| Workload | What must match direct Python |
| --- | --- |
| A · Support tickets | Tenant, ticket, category, urgency and both probability vectors |
| B · Product recommendations | Shopper, scores from both models and the ordered top ten among 50 candidates |

Both paths receive the same scheduled requests through a Go HTTP handler. P uses long-lived local pyproc workers over Unix sockets. H sends HTTP to long-lived FastAPI/Uvicorn processes on loopback. Each path loads the same scikit-learn models once per worker, uses one native compute thread per worker and shares a 150 ms deadline across both model calls. Direct Python establishes the expected result outside the API.

Inspect each `summary.json` and the corresponding `requests.jsonl`. The denominator includes every scheduled request. Latency starts at scheduled arrival. A missing response counts as 1,000 ms and makes the latency distribution a lower bound. Reject a phase if `Invalid` is true. A sender p99 delay above 2 ms invalidates a phase, even when every response is correct. Keep failed runs alongside repeat runs.

## What a local pilot found

An early harness run shared a four-vCPU quota and 16 GiB between client and server. Each path used two workers, two models and seed 101 at 200 requests/s for 50 seconds. These are diagnostic observations from a single run per combination. The harness has since gained stricter checks for model IDs and timing metadata.

| Workload | Path | Correct within 200 ms | All-request p95 | All-request p99 |
| --- | --- | ---: | ---: | ---: |
| Tickets | P | 9,999 / 10,000 | 3.95 ms | 11.76 ms |
| Tickets | H | 10,000 / 10,000 | 3.12 ms | 7.67 ms |
| Products | P | 10,000 / 10,000 | 2.65 ms | 6.76 ms |
| Products | H | 10,000 / 10,000 | 3.24 ms | 8.90 ms |

One ticket request on P had no response. After changing connection handling, a repeat on P returned 10,000 correct responses with p99 of 7.00 ms. The cause remains unknown. A later short smoke run with stricter validation returned 400 correct responses, but both P phases exceeded the sender-delay limit. Exclude those phases from performance comparisons.

## Before a production decision

Use a separate load generator. Give Go and **all** Python processes a combined budget of 8 vCPU and 16 GiB, then repeat at 16 vCPU and 32 GiB. Use the recipes in `bench/inference/README.md` to vary worker count, rotate adapter order and repeat seeds 101–103. Record per-run goodput, tail latency, queueing, peak memory, CPU and the impact of background work. Preserve manifests, revisions and raw logs with the run.

FastAPI is the first service comparison. gRPC, go-embed-python and go-plugin remain to be evaluated for applicability and cost. The pilot provides no evidence of fault-recovery parity. A lost FastAPI child can leave an unreachable port in circulation. The pyproc pool checks process health and relies on application-managed replacement. Review the [roadmap](../roadmap.md) before using these observations for sizing.
