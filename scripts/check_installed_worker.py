"""Verify worker wheels in isolated interpreters during upgrades and rollbacks."""

import argparse
import json
import runpy
import struct
import sys
import tomllib
from importlib import import_module
from importlib.metadata import version
from io import BytesIO
from pathlib import Path
from typing import Final


class _MemoryStream:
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


class InstalledWorker:
    """Check the package loaded by the active interpreter before testing its protocol."""

    __slots__ = ("__package", "__version")

    def __init__(self, expected: str) -> None:
        self.__package: Final = import_module("pyproc_worker")
        self.__version: Final = version("pyproc-worker")
        if not self.__package.__file__:
            raise SystemExit("Installed worker has no module path")
        module_path: Final = Path(self.__package.__file__).resolve()
        if self.__version != expected or not module_path.is_relative_to(
            Path(sys.prefix).resolve()
        ):
            raise SystemExit(
                f"Expected installed worker {expected}, found {self.__version} at {module_path}"
            )

    def describe(self) -> None:
        """Report both installed packages in the locked source rehearsal."""
        print(f"pyproc-worker {self.__version}, msgspec {version('msgspec')}")

    def smoke_test(self) -> None:
        """Round-trip an exact large request ID and a square via the installed worker."""
        runpy.run_path("worker/python/tests/contract_worker.py")
        request_id: Final = 2**53 + 1
        request: Final = {"id": request_id, "method": "square", "body": 12}
        stream: Final = _MemoryStream(json.dumps(request).encode())
        channel: Final = self.__package.FramedConnection(stream)
        worker: Final = self.__package.Worker("unused")
        if self.__version == "0.1.0":
            # Only the published legacy wheel requires its old writable attribute.
            worker.framed_conn = channel
            worker._handle_connection()
        else:
            worker.handle_connection(channel)
        frame: Final = stream.response
        if len(frame) < 4 or struct.unpack(">I", frame[:4])[0] != len(frame) - 4:
            raise SystemExit("Invalid response length")
        reply: Final = json.loads(frame[4:])
        if (
            reply.get("id") != request_id
            or reply.get("ok") is not True
            or reply.get("body") != 144
        ):
            raise SystemExit("Invalid square response")
        print(
            f"Installed pyproc-worker {self.__version} passed the in-memory JSON smoke test"
        )


def main() -> None:
    """Verify a source build or the published JSON baseline in a fresh environment."""
    parser: Final = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("project", type=Path)
    parser.add_argument("--smoke", choices=("published", "candidate"))
    args: Final = parser.parse_args()
    metadata: Final = tomllib.loads(args.project.read_text(encoding="utf-8"))
    expected: Final = (
        "0.1.0" if args.smoke == "published" else metadata["project"]["version"]
    )
    worker: Final = InstalledWorker(expected)
    if args.smoke:
        worker.smoke_test()
    else:
        worker.describe()


if __name__ == "__main__":
    main()
