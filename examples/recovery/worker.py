#!/usr/bin/env python3
"""Private fixture for the Go recovery drill. Never deploy this worker."""

from __future__ import annotations

import os
from dataclasses import dataclass
from pathlib import Path
from typing import Final

from pyproc_worker import expose, run_worker


@dataclass(frozen=True)
class _RecoveryDrill:
    """Only the Go harness can arm a fault in its private directory."""

    __generation: Final[str]
    __fault_marker: Final[Path]

    def double(self, request: dict[str, int]) -> dict[str, int | str]:
        """Double an integer or simulate a crash during the call."""
        doubled_value: Final = 2 * request["value"]
        # No request field can select a process or cause it to exit.
        if self.__generation == "initial" and self.__fault_marker.exists():
            os._exit(75)
        return {
            "id": request["id"],
            "result": doubled_value,
            "pid": os.getpid(),
            "generation": self.__generation,
        }


POOL_GENERATION: Final = os.environ["DRILL_GENERATION"]
FAULT_MARKER: Final = Path(__file__).with_name("inject")
_DRILL: Final = _RecoveryDrill(POOL_GENERATION, FAULT_MARKER)


@expose
def double(request: dict[str, int]) -> dict[str, int | str]:
    """Return the request, process and pool identifiers with the doubled value."""
    return _DRILL.double(request)


if __name__ == "__main__":
    run_worker()
