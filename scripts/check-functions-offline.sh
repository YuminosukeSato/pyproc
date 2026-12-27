#!/usr/bin/env bash
# Only the build may fetch dependencies. The test runs with no network or writable project files.
set -euo pipefail

cd "$(dirname "$0")/.."
trial=$(mktemp -d)
trap 'rm -rf -- "$trial"' EXIT

# Exclude checkout caches, virtual environments and previous builds from the image.
mkdir -p "$trial/src/pyproc_worker"
cp worker/python/{pyproject.toml,uv.lock,README.md,LICENSE,MANIFEST.in} "$trial/src/"
cp worker/python/pyproc_worker/*.py "$trial/src/pyproc_worker/"
cp -R examples/functions/testdata/shop "$trial/shop"
CGO_ENABLED=0 GOOS=linux go test -c -o "$trial/functions.test" ./examples/functions

docker build --iidfile "$trial/image-id" -f - "$trial" <<'DOCKERFILE'
FROM python:3.12-slim AS build
COPY --from=ghcr.io/astral-sh/uv:0.11.32 /uv /usr/local/bin/uv
WORKDIR /build
COPY src/ ./
RUN uv sync --locked --no-dev --no-install-project && \
    uv build --wheel --out-dir /dist && \
    uv pip install --python .venv/bin/python --no-deps /dist/*.whl

FROM python:3.12-slim
WORKDIR /app
COPY shop/ shop/
# This fixture models an existing application with its own venv-only dependency.
RUN python -m venv --without-pip /venv && \
    printf 'def as_count(value): return str(int(value))\n' > /venv/lib/python3.12/site-packages/business_rules.py && \
    printf 'from business_rules import as_count\n\ndef echo(value): return as_count(value)\n' > counts.py
COPY --from=build /build/.venv/lib/python3.12/site-packages/ /runtime/
COPY --chmod=755 functions.test /functions.test
ENV PYPROC_TEST_ROOT=/app PYPROC_TEST_PYTHON=/venv/bin/python PYPROC_TEST_RUNTIME=/runtime HOME=/tmp
DOCKERFILE

docker run --rm -i --network none --read-only --user 1000:1000 --cap-drop ALL \
    --security-opt no-new-privileges --tmpfs /tmp:rw,noexec,nosuid,nodev,mode=1777 \
    "$(cat "$trial/image-id")" /venv/bin/python -I -B - <<'PY'
import hashlib
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path
import subprocess
from types import MappingProxyType
from typing import Final


@dataclass(frozen=True)
class Project:
    """Observe the application and its virtual environment without modifying them."""

    __roots: Final[tuple[Path, ...]]

    @staticmethod
    def __fingerprint(path: Path) -> Path | str | None:
        """Retain symlink targets, directory markers and file contents separately."""
        if path.is_symlink():
            return path.readlink()
        if path.is_dir():
            return None
        return hashlib.sha256(path.read_bytes()).hexdigest()

    def snapshot(self) -> Mapping[Path, Path | str | None]:
        """Capture an immutable record of every entry in the project."""
        return MappingProxyType({
            path: self.__fingerprint(path)
            for root in self.__roots
            for path in root.rglob("*")
        })


project: Final = Project((Path("/app"), Path("/venv")))
before: Final = project.snapshot()
result: Final = subprocess.run(
    ["/functions.test", "-test.run", "^TestOfflineProject$", "-test.v", "-test.timeout=2m"],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
)
print(result.stdout, end="")
if project.snapshot() != before:
    raise SystemExit("Application or virtual environment changed")
result.check_returncode()
if not any(line.startswith("--- PASS: TestOfflineProject (") for line in result.stdout.splitlines()):
    raise SystemExit("Offline test missing or skipped")
print(f"Verified {len(before)} entries in /app and /venv. Added 0, changed 0, removed 0.")
PY
