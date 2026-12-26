#!/usr/bin/env python3
"""
Example worker that demonstrates cancellation support.
"""

import sys
import os
import time
import threading

# Add pyproc_worker to path
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "../../worker/python"))

from pyproc_worker import expose, run_worker
from pyproc_worker.cancellation import CancellationError, CancellableOperation

# Global state for testing cleanup
cleanup_performed = False
cleanup_lock = threading.Lock()


@expose
def slow_operation(req, cancel_event=None):
    """
    A slow operation that can be cancelled.

    Args:
        req: Dict with 'duration' key (in seconds)
        cancel_event: Threading event that signals cancellation

    Returns:
        Dict with result
    """
    duration_seconds = req.get("duration", 1.0)
    operation_id = req.get("id", 0)

    if cancel_event is None:
        # No cancellation support, just sleep
        time.sleep(duration_seconds)
        return {"completed": True, "id": operation_id}

    # Use CancellableOperation helper
    with CancellableOperation(cancel_event, check_interval=10) as operation:
        # Simulate work with periodic cancellation checks
        step_count = int(duration_seconds * 100)  # 10ms per step
        for step_index in range(step_count):
            operation.check()  # Check for cancellation
            time.sleep(0.01)  # Do some work

            # Simulate some processing
            if step_index % 10 == 0:
                print(f"Operation {operation_id}: Step {step_index}/{step_count}")

    return {"completed": True, "id": operation_id, "duration": duration_seconds}


@expose
def operation_with_cleanup(req, cancel_event=None):
    """
    An operation that performs cleanup on cancellation.

    Args:
        req: Dict with 'duration' and 'with_cleanup' keys
        cancel_event: Threading event that signals cancellation

    Returns:
        Dict with result
    """
    global cleanup_performed

    duration_seconds = req.get("duration", 1.0)
    cleanup_requested = req.get("with_cleanup", False)

    # Reset cleanup flag
    with cleanup_lock:
        cleanup_performed = False

    try:
        if cancel_event is None:
            time.sleep(duration_seconds)
        else:
            # Simulate work with cancellation checking
            step_count = int(duration_seconds * 100)
            for _ in range(step_count):
                if cancel_event.is_set():
                    raise CancellationError(0, "Operation cancelled")
                time.sleep(0.01)

        return {"completed": True, "cleanup_needed": False}

    except CancellationError:
        # Perform cleanup on cancellation
        if cleanup_requested:
            with cleanup_lock:
                cleanup_performed = True
                print("Cleanup performed after cancellation")
        raise

    finally:
        # Always cleanup resources
        if cleanup_requested and not cleanup_performed:
            with cleanup_lock:
                cleanup_performed = True
                print("Cleanup performed in finally block")


@expose
def check_cleanup(req):
    """
    Check if cleanup was performed.

    Returns:
        Dict with cleanup status
    """
    global cleanup_performed

    with cleanup_lock:
        return {"cleanup_done": cleanup_performed}


@expose
def cancellable_compute(req, cancel_event=None):
    """
    A CPU-intensive computation that can be cancelled.

    Args:
        req: Dict with 'iterations' key
        cancel_event: Threading event that signals cancellation

    Returns:
        Dict with computation result
    """
    iteration_count = req.get("iterations", 1000000)

    sum_of_squares = 0
    iterations_per_check = max(1, iteration_count // 100)  # Check 100 times

    for iteration in range(iteration_count):
        # Periodic cancellation check
        if cancel_event and iteration % iterations_per_check == 0:
            if cancel_event.is_set():
                return {
                    "completed": False,
                    "partial_result": sum_of_squares,
                    "iterations_done": iteration,
                }

        # Simulate computation
        sum_of_squares += iteration * iteration

    return {"completed": True, "result": sum_of_squares, "iterations": iteration_count}


@expose
def io_bound_operation(req, cancel_event=None):
    """
    An I/O-bound operation that respects cancellation.

    Args:
        req: Dict with 'chunks' key
        cancel_event: Threading event that signals cancellation

    Returns:
        Dict with processing result
    """
    chunk_count = req.get("chunks", 10)
    processed_chunks = []

    for chunk_index in range(chunk_count):
        # Check for cancellation before each I/O operation
        if cancel_event and cancel_event.is_set():
            return {"completed": False, "processed": processed_chunks}

        # Simulate I/O operation
        time.sleep(0.1)
        processed_chunks.append(f"chunk_{chunk_index}")

    return {"completed": True, "processed": processed_chunks, "count": len(processed_chunks)}


if __name__ == "__main__":
    # Run the worker
    socket_path = None
    if len(sys.argv) > 1:
        socket_path = sys.argv[1]

    run_worker(socket_path)
