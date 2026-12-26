#!/usr/bin/env python3
"""
Basic example worker for pyproc.
Demonstrates simple function exposure and usage.
"""

import sys
import os

# Add pyproc_worker to path
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "../../worker/python"))

from pyproc_worker import expose, run_worker


@expose
def predict(req):
    """
    Simple prediction function that multiplies input by 2.

    Args:
        req: Dict with 'value' key

    Returns:
        Dict with 'result' key
    """
    input_value = req.get("value", 0)
    return {"result": input_value * 2, "model": "simple-multiplier", "confidence": 0.99}


@expose
def process_batch(req):
    """
    Process a batch of values.

    Args:
        req: Dict with 'values' list

    Returns:
        Dict with processed results
    """
    input_values = req.get("values", [])
    doubled_values = [value * 2 for value in input_values]
    return {"results": doubled_values, "count": len(doubled_values), "sum": sum(doubled_values)}


@expose
def transform_text(req):
    """
    Simple text transformation.

    Args:
        req: Dict with 'text' and 'operation' keys

    Returns:
        Dict with transformed text
    """
    original_text = req.get("text", "")
    operation = req.get("operation", "upper")

    if operation == "upper":
        transformed_text = original_text.upper()
    elif operation == "lower":
        transformed_text = original_text.lower()
    elif operation == "reverse":
        transformed_text = original_text[::-1]
    else:
        transformed_text = original_text

    # Return with field names matching Go struct
    word_count = len(original_text.split())
    return {
        "transformed_text": transformed_text,
        "word_count": word_count,
        "original": original_text,
        "operation": operation,
    }


@expose
def compute_stats(req):
    """
    Compute statistics for a list of numbers.

    Args:
        req: Dict with 'numbers' list

    Returns:
        Dict with statistics
    """
    numbers = req.get("numbers", [])

    if not numbers:
        return {"count": 0, "mean": 0, "min": 0, "max": 0, "sum": 0}

    return {
        "count": len(numbers),
        "mean": sum(numbers) / len(numbers),
        "min": min(numbers),
        "max": max(numbers),
        "sum": sum(numbers),
    }


@expose
def echo_worker_id(req):
    """
    Echo back the request with worker ID for testing round-robin.

    Args:
        req: Dict with any content

    Returns:
        Dict with echo and worker_id placeholder
    """
    import time

    return {"echo": req, "timestamp": time.time()}


@expose
def slow_process(req):
    """
    Simulate a slow process for testing backpressure.

    Args:
        req: Dict with 'value' and optional 'sleep' duration

    Returns:
        Dict with processed value
    """
    import time

    sleep_seconds = req.get("sleep", 0.1)
    time.sleep(sleep_seconds)

    input_value = req.get("value", 0)
    return {"result": input_value * 2, "duration": sleep_seconds}


if __name__ == "__main__":
    # Run the worker
    # Socket path can be provided as command line argument or environment variable
    socket_path = None
    if len(sys.argv) > 1:
        socket_path = sys.argv[1]

    run_worker(socket_path)
