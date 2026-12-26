# Vision & roadmap

**Run Python like a local function from Go — no CGO, no microservices.**

Imagine a sale starts and thousands of shoppers open product pages at once. Your Go API already handles concurrent requests. Your ranking model already works in Python. Can you serve the recommendations on time, with the CPU and memory you have, without deploying another service?

That's the goal of pyproc. Go handlers share a pool of long-lived Python processes on the same host or in the same Pod. Each worker can load the model once and reuse it. You ship a Python runtime, your dependencies and the model alongside the Go application. You can keep the existing Python code and avoid maintaining a separate inference API.

[Quick start](getting-started/quick-start.md) · [Release roadmap](#release-roadmap) · [Versioning policy](compatibility/versioning-policy.md)

## What success looks like

A Go team can start with one Python function, check it against the predictions it already trusts, then choose how many workers to run. Before going live, the team can answer three questions.

- How many API requests receive every required prediction correctly and on time each second?
- When traffic doubles, how much time goes into waiting for a worker, and how much goes into Python execution?
- If a worker dies at peak load, what does the user see and how long does it take to restore capacity?

The same approach works for existing libraries. For example, a Go reporting endpoint can reuse a pandas aggregation that a data team already maintains.

## One pool, three ways to use it

These examples illustrate possible deployments. Each starts with concurrent API requests.

### Support software for businesses

A customer support team needs to route incoming tickets without delaying receipt.

1. **Across requests.** Go handlers accept tickets concurrently. Each handler sends the ticket text to an available Python worker. The Go application keeps the result associated with the correct tenant and ticket.
2. **Within a request.** Go can ask for category and urgency in parallel when two workers are available. If urgency is missing, the application can flag the ticket for manual review.
3. **Across historical records.** After a model change, the application can reclassify older tickets in small groups and reduce background work when new tickets arrive.

### Online retail

An online store wants to personalize pages during a sale.

1. **Across requests.** Many shoppers request recommendations at once. Go handlers send candidate features to the shared pool and apply a deadline to each call.
2. **Within a request.** Go can combine relevance and purchase-likelihood scores from independent Python functions. If the deadline expires, the store can show popular products and record a fallback.
3. **Across the catalog.** The team can reuse the scoring functions to refresh product scores in batches, limiting how many calls the refresh submits at once.

### Who controls the work?

pyproc limits concurrent calls across the pool and per worker. With the default limit of one call per worker, four healthy workers and a global limit of four can serve four calls at once. A fifth caller waits for capacity unless its context ends or the pool shuts down. Two scores for one request can use two of those slots.

The Go application decides whether to prioritize live traffic, limit waiting requests, retry safe operations or return a fallback. A caller deadline bounds waiting in Go. Python code may still be running after the caller returns. The host or container sets CPU and memory limits.

## Release roadmap

See the [changelog](community/changelog.md) for released versions. Future milestones are proposals. Each lists the evidence a team should have before adopting that version.

### v0.8.0 · Security baseline

Go v0.8.0 and pyproc-worker 0.2.0 verify the identity of locally launched workers, tighten socket permissions and enforce frame size limits. The pool detects unhealthy workers. A team operating this version needs a recovery procedure for lost capacity because the pool does not automatically restart crashed workers.

The worker package at this tag supports Python 3.9–3.12. See the [support matrix](compatibility/support-matrix.md) and [failure behavior](reference/failure-behavior.md). Check the exact Go and worker versions together before deploying.

### v0.9.0 · Freeze the public interfaces

**Goal.** A team can see which parts of its integration will remain compatible and reproduce the measurements it uses to size a pool.

- Freeze the Go and Python interfaces, configuration and wire format. Exercise supported version pairs in CI, including malformed messages, error handling and deadlines.
- Check that benchmarks call a real worker function, validate each response and calculate percentiles from sorted samples. Fail invalid runs. Report communication overhead separately from model inference.
- Start testing Python 3.13, 3.14 and 3.15. Record installation, dependency and integration results for each version.

### v0.10.0 · Measure concurrent inference

**Goal.** A team can choose between local workers and a separate service using evidence from its workload.

Try the [inference pilot](guides/inference.md) for the first two workloads and the FastAPI comparison.

- Publish reproducible ticket classification and product ranking workloads with trained models, pinned dependencies and reference predictions. Include an existing Python library example.
- Compare one worker, multiple workers, a warmed-up FastAPI service and gRPC. Evaluate go-embed-python and go-plugin with dedicated adapters. Document the extra code and exclude incompatible setups from speed comparisons. Start with 8 vCPUs and 16 GiB, then repeat on 16 vCPUs and 32 GiB. Use the same inputs, native thread settings, offered load and combined CPU and memory budget across Go and Python.
- Count API requests per second that return all required predictions correctly and on time. Track individual predictions, partial results, fallbacks, errors and timeouts separately. A page that shows popular products is still a missed recommendation.
- At baseline and twice the offered load, report worker wait time, Python execution time, end-to-end p95 and p99 latency, and peak memory. Show cold starts, steady traffic and the effect of running background jobs while requests arrive.

### v0.11.0 · Rehearse failures and recovery

**Goal.** An on-call engineer can detect lost capacity, protect the API and restore service using a tested runbook.

Run the [worker recovery drill](guides/recovery.md) to see how partial and total worker loss affect readiness.

- Saturate the pool, slow down a model and stop a worker during live traffic. Measure time to restore normal throughput and document which component restores capacity.
- Verify that accepted tickets remain accounted for and missing urgency scores reach review. Measure how often the store serves fallback products. Test graceful shutdown and rollback to a known working version pair.

### v1.0.0 · Make upgrades predictable

**Goal.** Teams can adopt a documented compatibility policy and independently verify a release.

Use the [upgrade and rollback guide](compatibility/upgrade.md) to test the candidate pair and see the remaining publication checks.

Finalize the public APIs, align Go and Python major versions, pass the compatibility suite and security audit, and publish the tested matrix, upgrade instructions and rollback procedure. Target verified Python support through 3.15. Evaluate each later Python release as it arrives and list support after its checks pass.

## When to use a separate service

Local workers suit trusted code that can ship and scale with the Go API. Each worker may hold a copy of each loaded model. More Go replicas can multiply that cost. Prefer a separate inference service when models must scale independently, multiple hosts need a shared GPU, or the workload needs a stronger isolation boundary. Python worker processes are not a security sandbox.

## Research beyond the release plan

Separate Python processes let workers run in parallel without competing for one global interpreter lock (GIL). A standard CPython worker still has its own GIL.

A separate research goal is to run a compatible Python worker with **no CPython dependency and no GIL**. [RustPython](https://github.com/RustPython/RustPython) is one candidate to investigate. An experiment must verify the runtime identity, rule out fallback to CPython, test the socket protocol, and check real library imports and predictions. Parallel execution inside one process needs its own test. Higher throughput across several processes cannot establish that property.

This research does not block v1.0.0. No alternative interpreter is promised for that release.

## Help shape the next release

Share a reproducible workload in a [GitHub issue](https://github.com/YuminosukeSato/pyproc/issues). Include your model or library version, CPU and memory budget, payload size, worker count, request deadline and what happened under load. Use synthetic or anonymized inputs and keep customer data private.
