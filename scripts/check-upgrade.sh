#!/usr/bin/env bash
# Rehearse both upgrade and rollback orders with fresh local workers.
# Requires Go 1.26, uv, CPython 3.12 and the v0.8.0 commit in Git history.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$root"
baseline=f2fd306d3dbd494b06ed14d389534dce5bd3a6e1 # v0.8.0
if ! git cat-file -e "$baseline^{commit}" 2>/dev/null; then
    echo "Missing v0.8.0 commit $baseline. Run git fetch origin refs/tags/v0.8.0 and retry." >&2
    exit 1
fi

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
work=$(cd "$work" && pwd -P)
unset PYTHONHOME PYTHONPATH VIRTUAL_ENV
export PYTHONNOUSERSITE=1 PYTHONSAFEPATH=1 GOWORK=off

# The baseline predates the contract tests. Run the same suite on both clients.
old="$work/v0.8.0"
mkdir "$old" "$work/candidate"
git archive "$baseline" | tar -xf - -C "$old"
mv "$old/worker/python" "$work/baseline"
mkdir -p "$old/worker/python/tests"
cp worker/python/tests/contract_worker.py "$old/worker/python/tests/"
cp -R integration "$old/"

# Build outside the checkout so setuptools cannot reuse stale build products.
cp -R worker/python/{pyproject.toml,uv.lock,README.md,LICENSE,MANIFEST.in,pyproc_worker} "$work/candidate/"
export UV_PROJECT_ENVIRONMENT="$work/venv"
uv sync --project "$work/candidate" --locked --python cpython@3.12 --no-install-project --no-dev
export PATH="$work/venv/bin:$PATH"
go version
python3 --version
for source in baseline candidate; do
    uv build --wheel --python "$work/venv/bin/python3" --out-dir "$work/$source/dist" "$work/$source"
done

check_pair() {
    local step=$1 client=$2 worker=$3
    printf '\n%s — Go %s, worker %s\n' "$step" "$client" "$worker"
    # Swap wheels in place while keeping the locked runtime dependencies fixed.
    uv pip install --python "$work/venv/bin/python3" --no-deps "$work/$worker/dist/"*.whl
    uv pip check --python "$work/venv/bin/python3"
    "$work/venv/bin/pyproc-worker" --help >/dev/null
    python3 -I - "$work/$worker/pyproject.toml" <<'PY'
from importlib.metadata import version
from pathlib import Path
import sys
import tomllib

import pyproc_worker

expected = tomllib.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))["project"]["version"]
installed = version("pyproc-worker")
path = Path(pyproc_worker.__file__).resolve()
if installed != expected or not path.is_relative_to(Path(sys.prefix).resolve()):
    sys.exit(f"Expected installed worker {expected}, found {installed} at {path}")
print(f"pyproc-worker {installed}, msgspec {version('msgspec')}")
PY
    local tree="$root"
    if [[ $client == v0.8.0 ]]; then
        tree="$old"
    fi
    (cd "$tree" && go test -mod=readonly -race -count=1 -timeout 2m ./integration)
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
