"""Exercise the CLI with a guarded worker script outside the current directory."""

from __future__ import annotations

import logging
import subprocess
import sys
from typing import TYPE_CHECKING, Final

import pytest

from pyproc_worker import Worker
from pyproc_worker.cli import main

if TYPE_CHECKING:
    from pathlib import Path


class TestWorkerCLI:
    @pytest.mark.parametrize(
        ("cli_options", "expected_socket"),
        [([], "env.sock"), (["--socket-path", "flag.sock"], "flag.sock")],
    )
    def test_launch_script(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        caplog: pytest.LogCaptureFixture,
        cli_options: list[str],
        expected_socket: str,
    ) -> None:
        """A guarded worker sees the selected socket and can import sibling code."""
        worker_script: Final = tmp_path / "worker.py"
        (tmp_path / "worker_helper.py").write_text("from pyproc_worker import run_worker\n")
        worker_script.write_text(
            "import logging, sys\n"
            "from worker_helper import run_worker\n"
            "if __name__ == '__main__':\n"
            "    assert sys.argv == [__file__]\n"
            "    assert logging.getLogger().getEffectiveLevel() == logging.WARNING\n"
            "    run_worker()\n",
        )
        started_sockets: Final[list[str]] = []
        monkeypatch.setattr(Worker, "start", lambda self: started_sockets.append(self.socket_path))
        monkeypatch.setenv("PYPROC_SOCKET_PATH", "env.sock")
        monkeypatch.setattr(
            sys,
            "argv",
            ["pyproc-worker", str(worker_script), "--log-level", "warning", *cli_options],
        )
        monkeypatch.setattr(sys, "path", sys.path.copy())
        with caplog.at_level(logging.INFO):
            main()
        sys.modules.pop("worker_helper")
        assert started_sockets == [expected_socket]

    def test_quiet_startup(self, tmp_path: Path) -> None:
        """The package must respect the CLI log level during built-in registration."""
        worker_script: Final = tmp_path / "quiet.py"
        worker_script.write_text("import logging\nlogging.info('quiet')\n")
        cli_run: Final = subprocess.run(  # noqa: S603 - fixed local interpreter and test fixture
            [sys.executable, "-m", "pyproc_worker.cli", str(worker_script), "--log-level", "error"],
            cwd=tmp_path,
            check=True,
            capture_output=True,
            text=True,
        )
        assert cli_run.stderr == ""
