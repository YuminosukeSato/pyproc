#!/usr/bin/env python3
"""Example worker that demonstrates cancellation support."""

from __future__ import annotations

import sys
import threading
import time
from dataclasses import dataclass, field
from itertools import accumulate
from pathlib import Path
from typing import Any, Final

# Use the local package when running directly from the checkout.
sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "worker" / "python"))

from pyproc_worker import expose, run_worker
from pyproc_worker.cancellation import CancellableOperation, CancellationError


@dataclass(frozen=True)
class _CleanupOperation:
    """Keep the latest cleanup status private and safe to read across threads."""

    __performed: Final[threading.Event] = field(
        default_factory=threading.Event, init=False
    )

    @property
    def performed(self) -> bool:
        """Report the status without exposing the event itself."""
        return self.__performed.is_set()

    def run(
        self,
        duration_seconds: float,
        cleanup_requested: bool,
        cancel_event: threading.Event | None,
    ) -> dict[str, bool]:
        """Run one operation and release its resources even after cancellation."""
        self.__performed.clear()
        try:
            if cancel_event is None:
                time.sleep(duration_seconds)
            else:
                for _ in range(int(duration_seconds * 100)):
                    if cancel_event.is_set():
                        raise CancellationError(0, "Operation cancelled")
                    time.sleep(0.01)
            return {"completed": True, "cleanup_needed": False}
        except CancellationError:
            if cleanup_requested:
                self.__performed.set()
                print("Cleanup performed after cancellation")
            raise
        finally:
            if cleanup_requested and not self.performed:
                self.__performed.set()
                print("Cleanup performed in finally block")


_CLEANUP: Final = _CleanupOperation()


@expose
def slow_operation(
    req: dict[str, Any],
    cancel_event: threading.Event | None = None,
) -> dict[str, Any]:
    """Simulate work in 10 ms steps with periodic cancellation checks."""
    duration_seconds: Final = req.get("duration", 1.0)
    operation_id: Final = req.get("id", 0)
    if cancel_event is None:
        time.sleep(duration_seconds)
        return {"completed": True, "id": operation_id}

    with CancellableOperation(cancel_event, check_interval=10) as operation:
        step_count: Final = int(duration_seconds * 100)
        for step_index in range(step_count):
            operation.check()
            time.sleep(0.01)
            if step_index % 10 == 0:
                print(f"Operation {operation_id}: Step {step_index}/{step_count}")

    return {"completed": True, "id": operation_id, "duration": duration_seconds}


@expose
def operation_with_cleanup(
    req: dict[str, Any],
    cancel_event: threading.Event | None = None,
) -> dict[str, bool]:
    """Perform the requested cleanup on completion or cancellation."""
    duration_seconds: Final = req.get("duration", 1.0)
    cleanup_requested: Final = req.get("with_cleanup", False)
    return _CLEANUP.run(duration_seconds, cleanup_requested, cancel_event)


@expose
def check_cleanup(req: dict[str, Any]) -> dict[str, bool]:
    """Check whether cleanup has been performed."""
    return {"cleanup_done": _CLEANUP.performed}


@expose
def cancellable_compute(
    req: dict[str, int],
    cancel_event: threading.Event | None = None,
) -> dict[str, int]:
    """Sum squares, returning work completed before cancellation."""
    iteration_count: Final = req.get("iterations", 1_000_000)
    iterations_per_check: Final = max(1, iteration_count // 100)
    iterations: Final = range(iteration_count)
    # Starting at zero gives one sum before each iteration and a final total.
    partial_sums: Final = accumulate((index * index for index in iterations), initial=0)
    for iteration, sum_of_squares in zip(iterations, partial_sums):
        if not cancel_event or iteration % iterations_per_check != 0:
            continue
        if cancel_event.is_set():
            return {
                "completed": False,
                "partial_result": sum_of_squares,
                "iterations_done": iteration,
            }

    return {
        "completed": True,
        "result": next(partial_sums),
        "iterations": iteration_count,
    }


@expose
def io_bound_operation(
    req: dict[str, int],
    cancel_event: threading.Event | None = None,
) -> dict[str, Any]:
    """Check cancellation before processing each simulated I/O chunk."""
    chunk_count: Final = req.get("chunks", 10)
    processed_chunks: Final[list[str]] = []
    for chunk_index in range(chunk_count):
        if cancel_event and cancel_event.is_set():
            return {"completed": False, "processed": processed_chunks}
        time.sleep(0.1)
        processed_chunks.append(f"chunk_{chunk_index}")

    return {
        "completed": True,
        "processed": processed_chunks,
        "count": len(processed_chunks),
    }


if __name__ == "__main__":
    socket_path: Final = sys.argv[1] if len(sys.argv) > 1 else None
    run_worker(socket_path)
