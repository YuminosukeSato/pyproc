"""Exercise both workloads on both adapters in fresh local processes."""

import argparse
import json
import os
import subprocess
import sys
import time
from pathlib import Path


def ready(log: Path, server: subprocess.Popen) -> str:
    """Wait for successful model probes and return the ephemeral API address."""
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline and server.poll() is None:
        for line in log.read_text().splitlines():
            if "ready adapter=" in line and " addr=" in line:
                return "http://" + line.split(" addr=")[-1] + "/"
        time.sleep(0.05)
    raise RuntimeError(f"server did not become ready, see {log}")


def trial(binary: Path, data: Path, adapter: str, args: argparse.Namespace) -> bool:
    """Run one isolated trial and preserve failed measurements for review."""
    out = args.root / f"{data.name}-{adapter}"
    log = out.with_suffix(".log")
    with log.open("x") as stream:
        server = subprocess.Popen(
            [
                str(binary),
                "serve",
                "-listen",
                "127.0.0.1:0",
                "-python",
                sys.executable,
                "-adapter",
                adapter,
                "-workers",
                str(args.workers),
                "-data",
                str(data),
                "-models",
                str(args.models),
            ],
            stderr=stream,
            stdout=stream,
            start_new_session=True,
        )
        try:
            result = subprocess.run(
                [
                    str(binary),
                    "run",
                    "-data",
                    str(data),
                    "-url",
                    ready(log, server),
                    "-plan",
                    f"{args.rate}x{args.seconds}",
                    "-verify",
                    "-out",
                    str(out),
                    "-models",
                    str(args.models),
                ],
                check=False,
                timeout=args.seconds + 30,
            )
        finally:
            server.terminate()
            try:
                server.wait(timeout=30)
            except subprocess.TimeoutExpired:
                # The session contains only this trial's owned server and its children.
                os.killpg(server.pid, 9)
                server.wait()
                raise
    return result.returncode == server.returncode == 0


def main() -> None:
    """Select the smoke or full data sizes, then run the local matrix."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--full", action="store_true")
    parser.add_argument("--workers", type=int, default=2)
    parser.add_argument("--models", type=int, choices=[1, 2], default=2)
    args = parser.parse_args()
    args.root = args.root.resolve()
    args.root.mkdir(parents=True, exist_ok=False)
    binary = args.root / "inference"
    subprocess.run(
        ["go", "build", "-o", str(binary), "."],
        check=True,
        env={**os.environ, "CGO_ENABLED": "0"},
    )
    args.rate, args.seconds = (100, 100) if args.full else (50, 2)
    failed = []
    for workload in ("A", "B"):
        data = args.root / workload
        subprocess.run(
            [
                sys.executable,
                "models.py",
                workload,
                str(data),
                "--train",
                "50000" if args.full else "500",
                "--size",
                str(args.rate * args.seconds),
            ],
            check=True,
        )
        for adapter in ("P", "H"):
            print(f"Running {workload} on {adapter}", flush=True)
            if not trial(binary, data, adapter, args):
                failed.append(f"{workload}-{adapter}")
            summary = json.loads(
                (args.root / f"{workload}-{adapter}/summary.json").read_text()
            )
            if summary["Phases"][0]["IntegrityErrors"]:
                raise SystemExit("integrity failure, stopping the pilot")
    if failed:
        raise SystemExit("failed or invalid trials: " + ", ".join(failed))


if __name__ == "__main__":
    main()
