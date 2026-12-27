#!/usr/bin/env bash
# Rehearse both upgrade and rollback orders with fresh local workers.
# Requires Go 1.26, uv, CPython 3.12 and the v0.8.0 commit in Git history.
set -euo pipefail

repo_root=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$repo_root"
baseline_commit=f2fd306d3dbd494b06ed14d389534dce5bd3a6e1 # v0.8.0
if ! git cat-file -e "$baseline_commit^{commit}" 2>/dev/null; then
    echo "Missing v0.8.0 commit $baseline_commit. Run git fetch origin refs/tags/v0.8.0 and retry." >&2
    exit 1
fi

trial_dir=$(mktemp -d)
trap 'rm -rf -- "$trial_dir"' EXIT
trial_dir=$(cd "$trial_dir" && pwd -P)
unset PYTHONHOME PYTHONPATH VIRTUAL_ENV
export PYTHONNOUSERSITE=1 PYTHONSAFEPATH=1 GOWORK=off

# The baseline predates the contract tests. Run the same suite on both clients.
baseline_go_dir="$trial_dir/v0.8.0"
mkdir "$baseline_go_dir" "$trial_dir/candidate"
git archive "$baseline_commit" | tar -xf - -C "$baseline_go_dir"
mv "$baseline_go_dir/worker/python" "$trial_dir/baseline"
mkdir -p "$baseline_go_dir/worker/python/tests"
cp worker/python/tests/contract_worker.py "$baseline_go_dir/worker/python/tests/"
cp -R integration "$baseline_go_dir/"

# Build outside the checkout so setuptools cannot reuse stale build products.
cp -R worker/python/{pyproject.toml,uv.lock,README.md,LICENSE,MANIFEST.in,pyproc_worker} "$trial_dir/candidate/"
export UV_PROJECT_ENVIRONMENT="$trial_dir/venv"
uv sync --project "$trial_dir/candidate" --locked --python cpython@3.12 --no-install-project --no-dev
export PATH="$trial_dir/venv/bin:$PATH"
go version
python3 --version
for worker_build in baseline candidate; do
    uv build --wheel --python "$trial_dir/venv/bin/python3" --out-dir "$trial_dir/$worker_build/dist" "$trial_dir/$worker_build"
done

check_pair() {
    local step_name=$1 go_revision=$2 worker_revision=$3
    printf '\n%s — Go %s, worker %s\n' "$step_name" "$go_revision" "$worker_revision"
    # Swap wheels in place while keeping the locked runtime dependencies fixed.
    uv pip install --python "$trial_dir/venv/bin/python3" --no-deps "$trial_dir/$worker_revision/dist/"*.whl
    uv pip check --python "$trial_dir/venv/bin/python3"
    "$trial_dir/venv/bin/pyproc-worker" --help >/dev/null
    python3 -I - "$trial_dir/$worker_revision/pyproject.toml" <<'PY'
from importlib.metadata import version
from pathlib import Path
import sys
import tomllib
from typing import Final

import pyproc_worker

expected_version: Final = tomllib.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))["project"]["version"]
installed_version: Final = version("pyproc-worker")
module_path: Final = Path(pyproc_worker.__file__).resolve()
if installed_version != expected_version or not module_path.is_relative_to(Path(sys.prefix).resolve()):
    sys.exit(f"Expected installed worker {expected_version}, found {installed_version} at {module_path}")
print(f"pyproc-worker {installed_version}, msgspec {version('msgspec')}")
PY
    local go_dir="$repo_root"
    if [[ $go_revision == v0.8.0 ]]; then
        go_dir="$baseline_go_dir"
    fi
    (cd "$go_dir" && go test -mod=readonly -race -count=1 -timeout 2m ./integration)
}

check_pair "Baseline"         v0.8.0    baseline
check_pair "Upgrade Go"       candidate baseline
check_pair "Upgrade worker"   candidate candidate
check_pair "Roll back Go"     v0.8.0    candidate
check_pair "Roll back worker" v0.8.0    baseline
check_pair "Upgrade worker"   v0.8.0    candidate
check_pair "Upgrade Go"       candidate candidate
check_pair "Roll back worker" candidate baseline
check_pair "Roll back Go"     v0.8.0    baseline
