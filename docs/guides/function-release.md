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
