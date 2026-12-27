"""Validate the Go benchmark's latency percentiles in microseconds."""

from __future__ import annotations

import math
from dataclasses import dataclass
from pathlib import Path
from typing import Final


@dataclass(frozen=True)
class LatencyReport:
    """Keep only the final benchmark row, excluding any calibration logs."""

    __fields: Final[tuple[str, ...]]

    @classmethod
    def parse(cls, output: str) -> LatencyReport:
        """Require one result containing the median in microseconds."""
        rows: Final = [
            tuple(line.split())
            for line in output.splitlines()
            if "p50_us" in line.split()
        ]
        if len(rows) != 1:
            raise SystemExit(f"Expected one latency result, got {len(rows)}")
        return cls(rows[0])

    def __metric(self, unit: str) -> float:
        """Read the positive number immediately preceding a unique unit."""
        if self.__fields.count(unit) != 1 or self.__fields.index(unit) == 0:
            raise SystemExit(f"Missing or duplicate benchmark metric {unit}")
        value: Final = float(self.__fields[self.__fields.index(unit) - 1])
        if not math.isfinite(value) or value <= 0:
            raise SystemExit(f"Invalid {unit} value {value}")
        return value

    def report(self) -> None:
        """Reject unordered percentiles and warn on the existing latency targets."""
        p50: Final = self.__metric("p50_us")
        p95: Final = self.__metric("p95_us")
        p99: Final = self.__metric("p99_us")
        print(f"Latency in µs: p50={p50}, p95={p95}, p99={p99}")
        if not p50 <= p95 <= p99:
            raise SystemExit("Latency percentiles are out of order")
        for name, value, target in (("p50", p50, 100), ("p99", p99, 500)):
            if value >= target:
                print(
                    f"::warning::{name} latency {value} µs misses the target of <{target} µs"
                )


if __name__ == "__main__":
    LatencyReport.parse(Path("benchmark_results.txt").read_text()).report()
