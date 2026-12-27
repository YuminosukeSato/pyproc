"""Command-line interface for pyproc-worker."""

from __future__ import annotations

import argparse
import logging
import os
import runpy
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Final


@dataclass(frozen=True)
class _WorkerScript:
    """A validated worker command with the original script spelling for argv."""

    __script: Final[str]
    __socket_path: Final[str | None]
    __log_level: Final[str]

    @classmethod
    def parse(cls) -> _WorkerScript:
        """Validate command-line arguments before changing the process environment."""
        parser: Final = argparse.ArgumentParser(
            description="Python worker for pyproc - Call Python from Go without CGO",
        )
        parser.add_argument("worker_script", help="Path to the Python worker script")
        parser.add_argument(
            "--socket-path",
            help="Unix domain socket path (overrides PYPROC_SOCKET_PATH)",
            default=None,
        )
        parser.add_argument(
            "--log-level",
            help="Logging level",
            choices=("debug", "info", "warning", "error"),
            default="info",
        )
        arguments: Final = parser.parse_args()
        if not Path(arguments.worker_script).is_file():
            parser.error("worker_script must be a file")
        return cls(arguments.worker_script, arguments.socket_path, arguments.log_level.upper())

    def run(self) -> None:
        """Run the script with sibling imports, argv and the main guard enabled."""
        if self.__socket_path is not None:
            os.environ["PYPROC_SOCKET_PATH"] = self.__socket_path
        # The package has already configured the root logger at import time.
        logging.getLogger().setLevel(self.__log_level)
        sys.path.insert(0, str(Path(self.__script).resolve().parent))
        sys.argv = [self.__script]
        runpy.run_path(self.__script, run_name="__main__")


def main() -> None:
    """Run the requested worker script."""
    _WorkerScript.parse().run()


if __name__ == "__main__":
    main()
