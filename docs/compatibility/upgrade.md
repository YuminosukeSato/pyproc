# Evaluate the 1.0.0 release pair

The candidate pairs **Go v1.0.0** with **pyproc-worker 1.0.0**. The version strings in a checkout identify the intended release. Verify publication separately on [GitHub Releases](https://github.com/YuminosukeSato/pyproc/releases) and [PyPI](https://pypi.org/project/pyproc-worker/). The previous source baseline pairs Go v0.8.0 with worker 0.2.0.

## Try the candidate

Use a clean checkout of the revision under review on Linux amd64, Go 1.26, uv and CPython 3.12. The race detector needs a C toolchain. The shipping Go program can be built with CGO disabled. Run these commands from the repository root.

```bash
uv sync --project worker/python --python 3.12 --locked --no-editable --extra dev --extra telemetry
export PATH="$PWD/worker/python/.venv/bin:$PATH"
pyproc-worker --help
python3 -I -m pytest -q --import-mode=importlib worker/python/tests
go test -race -count=1 -timeout 2m ./integration
go test -count=1 ./pkg/pyproc -run '^TestPublicSurface$'
CGO_ENABLED=0 go build -o /tmp/pyproc-cli ./cmd/pyproc
/tmp/pyproc-cli --version
```

Check your own model and native dependencies on the [interpreter you plan to deploy](support-matrix.md). The worker CLI now executes guarded scripts as `__main__`, resolves sibling imports from the script directory and applies `--socket-path` ahead of `PYPROC_SOCKET_PATH`. Check scripts that previously depended on an ignored socket flag. Rehearse these changes in an isolated directory with trusted code.

## Rehearse both upgrade orders

From a checkout containing the v0.8.0 commit, run the following command.

```bash
bash scripts/check-upgrade.sh
```

The script builds two worker wheels, installs one at a time in a temporary environment, verifies the import path and checks the same Go contracts against each pair. The baseline uses the current integration tests because it predates that suite. Keep the log and the exact candidate commit together.

| Step | Go client | Installed worker |
| --- | --- | --- |
| Start | v0.8.0 | 0.2.0 |
| Upgrade Go first | Candidate | 0.2.0 |
| Upgrade Python | Candidate | 1.0.0 |
| Roll back Go | v0.8.0 | 1.0.0 |
| Roll back Python | v0.8.0 | 0.2.0 |
| Upgrade Python first | v0.8.0 | 1.0.0 |
| Upgrade Go | Candidate | 1.0.0 |
| Roll back Python | Candidate | 0.2.0 |
| Roll back Go | v0.8.0 | 0.2.0 |

The nine local steps passed on Linux amd64 with Go 1.26.12 and CPython 3.12.14. They cover typed calls, concurrent batches, deadlines, errors and framed JSON and MessagePack exchanges. Each step starts fresh processes. A passing mixed pair is useful during migration. Deploy the final matched pair together.

## Roll out and reverse a deployment

1. Record the working binary, worker wheel, interpreter, dependency lock, model digest, configuration and resource limits. Save the previous deployment as a unit.
2. Test the candidate on an isolated replica. Check known predictions from every worker and compare deadline misses and memory with the working deployment. Do not route customer traffic to an unverified replica.
3. Shift a small share of traffic once those checks pass. Compare correct on-time responses, fallback counts and worker capacity. Stop the rollout on any incorrect output, lost ID or breach of the team's predefined limits.
4. Close admission to the affected generation. Follow the [pool recovery procedure](../guides/recovery.md) to drain or isolate it. Restore the recorded deployment, probe every worker and reconcile accepted request IDs before resuming work. Never blindly replay a write with an unknown outcome.

## What remains before publication

| Area | Evidence to retain |
| --- | --- |
| Public API and packaging | Reviewed surface snapshot, [versioning policy](versioning-policy.md), seven installed-worker CI jobs and both upgrade orders for the release commit |
| Concurrent inference | Repeated [comparison runs](../guides/inference.md) on dedicated 8 vCPU / 16 GiB and 16 vCPU / 32 GiB systems, with raw results, memory and CPU limits |
| Operations | Six-hour soak, sustained failure and rollback exercises, no unaccounted accepted requests, repeated recovery windows and reconciliation after batch restart |
| Security | Independent review of the release revision, findings and resolutions, dependency review and both software bills of materials |
| Distribution | Independent pull request approval, merged commit on main, matching versions, PyPI trusted publishing configured and a clean installation from each published registry |

The tag workflow reruns compatibility checks, verifies the stable version pair and uses the tested Python 3.12 build for publication. A GitHub release alone cannot confirm that a Python wheel reached PyPI. Verify both downloads and replay known predictions before upgrading a production deployment.
