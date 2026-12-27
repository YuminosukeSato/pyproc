"""Exercise the benchmark checks without running a timed Go benchmark."""

from contextlib import redirect_stdout
from io import StringIO
from typing import Final
from unittest import TestCase

from check_latency import LatencyReport


class TestLatencyReport(TestCase):
    """Keep CI thresholds and invalid output handling stable."""

    __ROW: Final = "BenchmarkLatency 10 60 p50_us 90 p95_us 125 p99_us 1 allocs/op"

    def test_select_final_metrics(self) -> None:
        """Ignore calibration logs and accept one ordered result."""
        output: Final = StringIO()
        with redirect_stdout(output):
            LatencyReport.parse(f"log p50=70µs\n{self.__ROW}\nPASS").report()
        self.assertEqual(
            output.getvalue(), "Latency in µs: p50=60.0, p95=90.0, p99=125.0\n"
        )

    def test_thresholds_warn(self) -> None:
        """Both targets are exclusive, with non-blocking warnings at equality."""
        output: Final = StringIO()
        with redirect_stdout(output):
            LatencyReport.parse("100 p50_us 100 p95_us 500 p99_us").report()
        self.assertEqual(output.getvalue().count("::warning::"), 2)

    def test_malformed_benchmarks_fail(self) -> None:
        """Reject absent, duplicate, non-finite, non-positive or unordered data."""
        for output in (
            "PASS",
            f"{self.__ROW}\n{self.__ROW}",
            self.__ROW + " 60 p95_us",
            self.__ROW.replace("p99_us", "p99_ms"),
            self.__ROW.replace("125", "inf"),
            self.__ROW.replace("90", "nan"),
            self.__ROW.replace("60", "0"),
            self.__ROW.replace("60", "-1"),
            self.__ROW.replace("90", "50"),
        ):
            with (
                self.subTest(output=output),
                redirect_stdout(StringIO()),
                self.assertRaises(SystemExit),
            ):
                LatencyReport.parse(output).report()
