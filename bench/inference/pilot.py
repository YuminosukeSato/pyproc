"""Exercise both workloads on both adapters in fresh local processes."""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Final


@dataclass(frozen=True)
class Pilot:
    """Keep the execution settings fixed across all four trials."""

    root: Final[Path]
    workers: Final[int]
    models: Final[int]
    requests_per_second: Final[int]
    duration_seconds: Final[int]

    @staticmethod
    def ready(server_log: Path, server: subprocess.Popen) -> str:
        """Wait for successful model probes and return the ephemeral API address."""
        deadline: Final = time.monotonic() + 120
        while time.monotonic() < deadline and server.poll() is None:
            for line in server_log.read_text().splitlines():
                if "ready adapter=" in line and " addr=" in line:
                    return "http://" + line.split(" addr=")[-1] + "/"
            time.sleep(0.05)
        raise RuntimeError(f"server did not become ready, see {server_log}")

    @staticmethod
    def __stop(server: subprocess.Popen) -> None:
        """Stop the server and reap its private process group on timeout."""
        server.terminate()
        try:
            server.wait(timeout=30)
        except subprocess.TimeoutExpired:
            # The session contains only this trial's owned server and its children.
            os.killpg(server.pid, 9)
            server.wait()
            raise

    def trial(self, inference_binary: Path, fixture_dir: Path, adapter: str) -> bool:
        """Run one isolated trial and preserve failed measurements for review."""
        results_dir: Final = self.root / f"{fixture_dir.name}-{adapter}"
        server_log: Final = results_dir.with_suffix(".log")
        with server_log.open("x") as log_file:
            server: Final = subprocess.Popen(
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
                    str(self.workers),
                    "-data",
                    str(fixture_dir),
                    "-models",
                    str(self.models),
                ],
                stderr=log_file,
                stdout=log_file,
                start_new_session=True,
            )
            try:
                replay_result: Final = subprocess.run(
                    [
                        str(inference_binary),
                        "run",
                        "-data",
                        str(fixture_dir),
                        "-url",
                        ready(server_log, server),
                        "-plan",
                        f"{self.requests_per_second}x{self.duration_seconds}",
                        "-verify",
                        "-out",
                        str(results_dir),
                        "-models",
                        str(self.models),
                    ],
                    check=False,
                    timeout=self.duration_seconds + 30,
                )
            finally:
                self.__stop(server)
        return replay_result.returncode == server.returncode == 0

    def __generate(self, workload: str, training_size: int) -> Path:
        """Create a single fixture shared by both adapters."""
        fixture_dir: Final = self.root / workload
        subprocess.run(
            [
                sys.executable,
                "models.py",
                workload,
                str(fixture_dir),
                "--train",
                str(training_size),
                "--size",
                str(self.requests_per_second * self.duration_seconds),
            ],
            check=True,
        )
        return fixture_dir

    def __check_integrity(self, workload: str, adapter: str) -> None:
        """Stop before the next trial if this adapter produced incorrect results."""
        summary_path: Final = self.root / f"{workload}-{adapter}/summary.json"
        summary: Final = json.loads(summary_path.read_text())
        if summary["Phases"][0]["IntegrityErrors"]:
            raise SystemExit("integrity failure, stopping the pilot")

    def run(self, training_size: int) -> None:
        """Build the local binary and replay each workload with both adapters."""
        self.root.mkdir(parents=True, exist_ok=False)
        inference_binary: Final = self.root / "inference"
        subprocess.run(
            ["go", "build", "-o", str(inference_binary), "."],
            check=True,
            env={**os.environ, "CGO_ENABLED": "0"},
        )
        failed_trials: Final[list[str]] = []
        fixtures: Final = (
            self.__generate(workload, training_size) for workload in ("A", "B")
        )
        for fixture_dir in fixtures:
            for adapter in ("P", "H"):
                print(f"Running {fixture_dir.name} on {adapter}", flush=True)
                if not self.trial(inference_binary, fixture_dir, adapter):
                    failed_trials.append(f"{fixture_dir.name}-{adapter}")
                self.__check_integrity(fixture_dir.name, adapter)
        if failed_trials:
            raise SystemExit("failed or invalid trials: " + ", ".join(failed_trials))


ready: Final = Pilot.ready


def trial(
    inference_binary: Path, fixture_dir: Path, adapter: str, args: argparse.Namespace
) -> bool:
    """Run an isolated trial with the supplied command-line settings."""
    pilot: Final = Pilot(
        args.root,
        args.workers,
        args.models,
        args.requests_per_second,
        args.duration_seconds,
    )
    return pilot.trial(inference_binary, fixture_dir, adapter)


def main() -> None:
    """Select the smoke or full data sizes, then run the local matrix."""
    parser: Final = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--full", action="store_true")
    parser.add_argument("--workers", type=int, default=2)
    parser.add_argument("--models", type=int, choices=[1, 2], default=2)
    args: Final = parser.parse_args()
    pilot: Final = Pilot(
        root=args.root.resolve(),
        workers=args.workers,
        models=args.models,
        requests_per_second=100 if args.full else 50,
        duration_seconds=100 if args.full else 2,
    )
    pilot.run(training_size=50000 if args.full else 500)


if __name__ == "__main__":
    main()
