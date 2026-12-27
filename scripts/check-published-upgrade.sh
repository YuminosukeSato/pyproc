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
    "$trial/$worker/bin/python3" -I -B - "$worker" <<'PY'
from importlib.metadata import version
from io import BytesIO
import json
from pathlib import Path
import runpy
import struct
import sys
import tomllib
from typing import Final

import pyproc_worker

candidate: Final = tomllib.loads(Path("worker/python/pyproject.toml").read_text(encoding="utf-8"))
expected: Final = "0.1.0" if sys.argv[1] == "published" else candidate["project"]["version"]
if version("pyproc-worker") != expected or not Path(pyproc_worker.__file__).resolve().is_relative_to(
    Path(sys.prefix).resolve()
):
    sys.exit(f"Expected installed pyproc-worker {expected}")

runpy.run_path("worker/python/tests/contract_worker.py")
request_id: Final = 2**53 + 1
request: Final = json.dumps({"id": request_id, "method": "square", "body": 12}).encode()


class MemoryStream:
    """Exercise installed JSON framing without binding a socket."""

    __slots__ = ("__incoming", "__outgoing")

    def __init__(self, payload: bytes) -> None:
        self.__incoming: Final = BytesIO(struct.pack(">I", len(payload)) + payload)
        self.__outgoing: Final = BytesIO()

    def recv(self, size: int) -> bytes:
        return self.__incoming.read(size)

    def sendall(self, payload: bytes) -> None:
        self.__outgoing.write(payload)

    @property
    def response(self) -> bytes:
        return self.__outgoing.getvalue()


stream: Final = MemoryStream(request)
channel: Final = pyproc_worker.FramedConnection(stream)
worker: Final = pyproc_worker.Worker("unused")
if sys.argv[1] == "published":
    # Only the 0.1.0 wheel stores its current connection on the worker.
    worker.framed_conn = channel
    worker._handle_connection()
else:
    worker.handle_connection(channel)
frame: Final = stream.response
if len(frame) < 4 or struct.unpack(">I", frame[:4])[0] != len(frame) - 4:
    sys.exit("Invalid response length")
reply: Final = json.loads(frame[4:])
if reply.get("id") != request_id or reply.get("ok") is not True or reply.get("body") != 144:
    sys.exit("Invalid square response")
print(f"Installed pyproc-worker {expected} passed the in-memory JSON smoke test")
PY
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
