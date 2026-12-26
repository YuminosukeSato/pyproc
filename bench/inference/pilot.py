"""Exercise both workloads on both adapters in fresh local processes."""

import argparse
import json
import os
import subprocess
import sys
import time
from pathlib import Path


def ready(server_log: Path, server: subprocess.Popen) -> str:
    """Wait for successful model probes and return the ephemeral API address."""
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline and server.poll() is None:
        for line in server_log.read_text().splitlines():
            if "ready adapter=" in line and " addr=" in line:
                return "http://" + line.split(" addr=")[-1] + "/"
        time.sleep(0.05)
    raise RuntimeError(f"server did not become ready, see {server_log}")


def trial(
    inference_binary: Path, fixture_dir: Path, adapter: str, args: argparse.Namespace
) -> bool:
    """Run one isolated trial and preserve failed measurements for review."""
    results_dir = args.root / f"{fixture_dir.name}-{adapter}"
    server_log = results_dir.with_suffix(".log")
    with server_log.open("x") as log_file:
        server = subprocess.Popen(
            [
                str(inference_binary),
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
                str(fixture_dir),
                "-models",
                str(args.models),
            ],
            stderr=log_file,
            stdout=log_file,
            start_new_session=True,
        )
        try:
            replay_result = subprocess.run(
                [
                    str(inference_binary),
                    "run",
                    "-data",
                    str(fixture_dir),
                    "-url",
                    ready(server_log, server),
                    "-plan",
                    f"{args.requests_per_second}x{args.duration_seconds}",
                    "-verify",
                    "-out",
                    str(results_dir),
                    "-models",
                    str(args.models),
                ],
                check=False,
                timeout=args.duration_seconds + 30,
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
    return replay_result.returncode == server.returncode == 0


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
    inference_binary = args.root / "inference"
    subprocess.run(
        ["go", "build", "-o", str(inference_binary), "."],
        check=True,
        env={**os.environ, "CGO_ENABLED": "0"},
    )
    args.requests_per_second, args.duration_seconds = (
        (100, 100) if args.full else (50, 2)
    )
    failed_trials = []
    for workload in ("A", "B"):
        fixture_dir = args.root / workload
        subprocess.run(
            [
                sys.executable,
                "models.py",
                workload,
                str(fixture_dir),
                "--train",
                "50000" if args.full else "500",
                "--size",
                str(args.requests_per_second * args.duration_seconds),
            ],
            check=True,
        )
        for adapter in ("P", "H"):
            print(f"Running {workload} on {adapter}", flush=True)
            if not trial(inference_binary, fixture_dir, adapter, args):
                failed_trials.append(f"{workload}-{adapter}")
            summary = json.loads(
                (args.root / f"{workload}-{adapter}/summary.json").read_text()
            )
            if summary["Phases"][0]["IntegrityErrors"]:
                raise SystemExit("integrity failure, stopping the pilot")
    if failed_trials:
        raise SystemExit("failed or invalid trials: " + ", ".join(failed_trials))


if __name__ == "__main__":
    main()
