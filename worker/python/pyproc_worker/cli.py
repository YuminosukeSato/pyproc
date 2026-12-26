"""Command-line interface for pyproc-worker."""

import argparse
import logging
import os
import runpy
import sys
from pathlib import Path


def main() -> None:
    """Run the main entry point for CLI."""
    parser = argparse.ArgumentParser(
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
        choices=["debug", "info", "warning", "error"],
        default="info",
    )

    args = parser.parse_args()

    worker_script = Path(args.worker_script)
    if not worker_script.is_file():
        parser.error("worker_script must be a file")
    if args.socket_path is not None:
        os.environ["PYPROC_SOCKET_PATH"] = args.socket_path

    # The package has already configured the root logger at import time.
    logging.getLogger().setLevel(args.log_level.upper())

    # Match `python worker.py` for sibling imports, argv and the main guard.
    sys.path.insert(0, str(worker_script.resolve().parent))
    sys.argv = [args.worker_script]
    runpy.run_path(args.worker_script, run_name="__main__")


if __name__ == "__main__":
    main()
