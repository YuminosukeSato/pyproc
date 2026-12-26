#!/usr/bin/env python3
"""Private fixture for the Go recovery drill. Never deploy this worker."""

from __future__ import annotations

import os
from pathlib import Path

from pyproc_worker import expose, run_worker

POOL_GENERATION = os.environ["DRILL_GENERATION"]
FAULT_MARKER = Path(__file__).with_name("inject")


@expose
def double(request: dict[str, int]) -> dict[str, int | str]:
    """Double an integer or simulate a crash during the call.

    Args:
        request: A synthetic request ID and value.

    Returns:
        The result with the request, process and pool identities.

    """
    doubled_value = 2 * request["value"]
    # Only the Go harness arms this fault in its private directory.
    # No request field can select a process or cause it to exit.
    if POOL_GENERATION == "initial" and FAULT_MARKER.exists():
        os._exit(75)
    return {
        "id": request["id"],
        "result": doubled_value,
        "pid": os.getpid(),
        "generation": POOL_GENERATION,
    }


if __name__ == "__main__":
    run_worker()
