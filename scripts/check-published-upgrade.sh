#!/usr/bin/env bash
# Rehearse the published 0.1.0 worker and a locally built candidate on CPython 3.12.
# This supplements check-upgrade.sh. No live requests cross process generations.
set -euo pipefail

if (( $# > 1 )) || [[ $# == 1 && $1 != --smoke-only ]]; then
    echo "usage: $0 [--smoke-only]" >&2
    exit 2
fi
repo_root=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$repo_root"
trial=$(mktemp -d)
trap 'rm -rf -- "$trial"' EXIT
trial=$(cd "$trial" && pwd -P)
unset PYTHONHOME PYTHONPATH VIRTUAL_ENV UV_INDEX UV_INDEX_URL UV_EXTRA_INDEX_URL UV_FIND_LINKS
export PYTHONNOUSERSITE=1 PYTHONSAFEPATH=1 GOWORK=off
export UV_NO_CONFIG=1 UV_PYTHON_DOWNLOADS=never UV_DEFAULT_INDEX=https://pypi.org/simple
export GOPROXY=https://proxy.golang.org

# Keep the old environment intact for rollback. The PyPI wheel has no runtime dependencies.
uv venv --python cpython@3.12 "$trial/published"
"$trial/published/bin/python3" -I -B - "$trial" <<'PY'
import hashlib
import json
from pathlib import Path
import sys
from typing import Final
from urllib.request import urlopen

sys.path.insert(0, str(Path("scripts").resolve()))
from check_distribution import check

name: Final = "pyproc_worker-0.1.0-py3-none-any.whl"
pin: Final = "86e0e90f1d7469f0fbd7cce3f593d93ce3fb0b3135585ee25c7e17a178430e38"
with urlopen("https://pypi.org/pypi/pyproc-worker/json", timeout=15) as response:
    metadata: Final = json.load(response)
if check(metadata, "0.1.0", [])[name] != pin:
    sys.exit("The PyPI wheel digest changed")
url: Final = next(row["url"] for row in metadata["releases"]["0.1.0"] if row["filename"] == name)
if not url.startswith("https://files.pythonhosted.org/"):
    sys.exit("Unexpected PyPI file host")
with urlopen(url, timeout=30) as response:
    data: Final = response.read()
if hashlib.sha256(data).hexdigest() != pin:
    sys.exit("Downloaded wheel digest mismatch")
(Path(sys.argv[1]) / name).write_bytes(data)
print(f"{name} SHA-256 {pin}")
PY
uv pip install --python "$trial/published/bin/python3" --no-deps "$trial"/pyproc_worker-*.whl

mkdir "$trial/src"
cp -R worker/python/{pyproject.toml,uv.lock,README.md,LICENSE,MANIFEST.in,pyproc_worker} "$trial/src/"
UV_PROJECT_ENVIRONMENT="$trial/candidate" uv sync --project "$trial/src" --locked \
    --python cpython@3.12 --no-install-project --no-dev
uv build --wheel --python "$trial/candidate/bin/python3" --out-dir "$trial/dist" "$trial/src"
uv pip install --python "$trial/candidate/bin/python3" --no-deps "$trial/dist/"*.whl

# Exercise both installed frame handlers before starting any Go processes.
for worker in published candidate; do
    uv pip check --python "$trial/$worker/bin/python3"
    "$trial/$worker/bin/pyproc-worker" --help >/dev/null
    "$trial/$worker/bin/python3" -I -B scripts/check_installed_worker.py \
        worker/python/pyproject.toml --smoke "$worker"
done
if [[ ${1-} == --smoke-only ]]; then
    echo "Smoke checks only. Go integration and rollback were not exercised."
    exit 0
fi

baseline_commit=f2fd306d3dbd494b06ed14d389534dce5bd3a6e1 # v0.8.0
baseline_go="$trial/v0.8.0"
mkdir "$baseline_go"
git archive "$baseline_commit" | tar -xf - -C "$baseline_go"
rm -rf -- "$baseline_go/worker/python"
mkdir -p "$baseline_go/worker/python/tests"
cp worker/python/tests/contract_worker.py "$baseline_go/worker/python/tests/"
cp -R integration "$baseline_go/"

check_pair() {
    local go_dir="$repo_root"
    local -a options=()
    if [[ $1 == v0.8.0 ]]; then
        go_dir="$baseline_go"
    fi
    printf '\nGo %s, worker %s\n' "$1" "$2"
    if [[ $2 == published ]]; then
        echo "0.1.0 is JSON-only. Excluding TestWire/msgpack."
        options=(-skip '^TestWire$/^msgpack$')
    fi
    (cd "$go_dir" && PATH="$trial/$2/bin:$PATH" go test -mod=readonly -race -count=1 \
        -timeout 2m "${options[@]}" ./integration)
}

go version
check_pair v0.8.0    published
check_pair candidate published
check_pair candidate candidate
check_pair v0.8.0    candidate
check_pair v0.8.0    published
check_pair v0.8.0    candidate
check_pair candidate candidate
check_pair candidate published
check_pair v0.8.0    published
