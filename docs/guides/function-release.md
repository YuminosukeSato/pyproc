# Function binding release checks

## Establish what users can install

The [v0.8.0 workflow](https://github.com/YuminosukeSato/pyproc/actions/runs/51900508066/job/160462813987) failed at Trusted Publishing with `invalid-publisher`. The [registry](https://pypi.org/project/pyproc-worker/#history) listed 0.1.0 on 2026-12-27. The v0.8.0 source declares 0.2.0. The candidate branch inherits the proposed 1.0.0 version from #118. Keep the candidate private to the test environment until release approval.

Run from the repository root. The second command must fail while 0.2.0 is absent.

```bash
python3 scripts/check_distribution.py 0.1.0
python3 scripts/check_distribution.py 0.2.0
```

Before publishing, the project owner must verify the Trusted Publisher for repository `YuminosukeSato/pyproc`, workflow `release.yml` and environment `pypi`. Do not reuse immutable releases. Record the proposed Go tag, the CLI version and the worker version. After publication compare both original files retained from the approved job against PyPI. A metadata-only check cannot verify local bytes.

```bash
python3 scripts/check_distribution.py 1.0.0 dist/pyproc_worker-1.0.0-py3-none-any.whl dist/pyproc_worker-1.0.0.tar.gz
```

## Upgrade and rollback

Run [the existing rehearsal](../compatibility/upgrade.md) against its pinned source baseline. Its 0.2.0 wheel only proves source compatibility. For actual 0.1.0 installations, keep the old Go binary and environment together. Build an independent environment with the candidate wheel, test the new Go binary and worker together, drain old calls, then switch over. Keep the old environment intact for rollback. A worker lacking the binding entry point cannot handle the new API. Do not route function requests to it.

Before a stable release, repeat the transition with the published 0.1.0 artifacts and a workload in flight. Reconcile accepted requests, completions, failures and unknown outcomes. Do not replay an unknown outcome automatically. Independently verify that a clean installation from both public registries can run the example and roll back to the recorded pair.

## Performance and recovery evidence

Keep every trial from [the inference comparison](../../bench/inference/README.md), including the original invalid run. Reconcile each trial separately and save the report outside the input directory.

```bash
go run ./bench/inference reconcile -dir /tmp/verify-P-A > /tmp/verify-P-A.reconciliation.json
go test -race -count=1 ./bench/inference ./examples/recovery
```

Investigate every missing ID. An optional server trace in a separate diagnostic run can narrow the stage of a failure. It adds I/O and changes the timing. A clean rerun alone cannot establish why the earlier response was missing. Reconciliation checks completeness. Evaluate late responses, fallback and HTTP failures separately against the comparison criteria.

Use dedicated 8 and 16 vCPU hosts, retain raw results and invalid attempts, and complete the six-hour workload. Exercise [recovery](recovery.md) and rollback while requests are arriving. Record disruption time and accepted, completed, failed and unresolved IDs. A pool recreated by the application only demonstrates that recovery procedure. Retain independent review of the security boundary and an operator rehearsal as separate gates.

## Verify the installed distributions

Run from a checkout with the v0.8.0 commit available, Go 1.26, uv and CPython 3.12. The published rehearsal downloads the pinned 0.1.0 wheel, verifies its SHA-256 and builds a separate candidate. It tests the original JSON path for 0.1.0. MessagePack checks apply only to the candidate in this rehearsal. The 0.2.0 source rehearsal remains unchanged.

```bash
python3 -m unittest discover -s scripts -p test_check_distribution.py
bash scripts/check-published-upgrade.sh --smoke-only
bash scripts/check-published-upgrade.sh
```

The first script mode tests in-memory frames using installed workers. The full mode additionally tests real sockets and nine client/worker combinations across both upgrade orders. No operations are in flight between steps.

Use Docker on a Linux host to verify the [example](functions.md). The build needs network access. The test container has no external network and uses a read-only filesystem with a writable temporary directory. It runs under a non-root user, compares the original Python response with the exchange value, checks direct and generated calls across restarts and compares snapshots of the application and virtual environment.

```bash
bash scripts/check-functions-offline.sh
```
