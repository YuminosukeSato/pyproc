#!/usr/bin/env python3
"""Private fixture for the Go recovery drill. Never deploy this worker."""

from __future__ import annotations

import os
from pathlib import Path

from pyproc_worker import expose, run_worker

GENERATION = os.environ["DRILL_GENERATION"]
INJECT = Path(__file__).with_name("inject")


@expose
def double(req: dict[str, int]) -> dict[str, int | str]:
    """Double an integer or simulate a crash during the call.

    Args:
        req: A synthetic request ID and value.

    Returns:
        The result with the request, process and pool identities.

    """
    result = 2 * req["value"]
    # Only the Go harness arms this fault in its private directory.
    # No request field can select a process or cause it to exit.
    if GENERATION == "initial" and INJECT.exists():
        os._exit(75)
    return {
        "id": req["id"],
        "result": result,
        "pid": os.getpid(),
        "generation": GENERATION,
    }


if __name__ == "__main__":
    run_worker()
