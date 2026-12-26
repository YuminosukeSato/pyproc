#!/usr/bin/env python3
"""
Base functions for RPC server benchmarking.
All RPC servers will expose these same methods for fair comparison.
"""

import time
import statistics


def predict(params):
    """Simple prediction function that multiplies input by 2."""
    if isinstance(params, dict):
        input_value = params.get("value", 0)
    elif isinstance(params, (list, tuple)) and len(params) > 0:
        input_value = params[0] if isinstance(params[0], dict) else params[0]
        if isinstance(input_value, dict):
            input_value = input_value.get("value", 0)
    else:
        input_value = params if isinstance(params, (int, float)) else 0

    return {"result": input_value * 2, "model": "simple-multiplier", "confidence": 0.99}


def process_batch(params):
    """Process a batch of values."""
    if isinstance(params, dict):
        input_values = params.get("values", [])
        metadata = params.get("metadata", {})
    else:
        input_values = params if isinstance(params, list) else []
        metadata = {}

    doubled_values = [value * 2 for value in input_values]
    return {
        "results": doubled_values,
        "count": len(doubled_values),
        "sum": sum(doubled_values),
        "metadata": metadata,
    }


def compute_stats(params):
    """Compute statistics for a list of numbers."""
    if isinstance(params, dict):
        numbers = params.get("numbers", [])
        stat_options = params.get("options", {})
    else:
        numbers = params if isinstance(params, list) else []
        stat_options = {}

    if not numbers:
        return {"count": 0, "mean": 0, "min": 0, "max": 0, "sum": 0}

    summary = {
        "count": len(numbers),
        "mean": statistics.mean(numbers),
        "min": min(numbers),
        "max": max(numbers),
        "sum": sum(numbers),
    }

    # Add optional statistics based on options
    if stat_options.get("compute_variance"):
        summary["variance"] = statistics.variance(numbers) if len(numbers) > 1 else 0
    if stat_options.get("compute_std_dev"):
        summary["std_dev"] = statistics.stdev(numbers) if len(numbers) > 1 else 0
    if stat_options.get("compute_median"):
        summary["median"] = statistics.median(numbers)

    return summary


def echo_test(params):
    """Echo back the request for testing."""
    return {"echo": params, "timestamp": time.time()}


def health():
    """Health check endpoint."""
    return {"status": "healthy", "timestamp": time.time()}


# Method registry for easy lookup
METHODS = {
    "predict": predict,
    "process_batch": process_batch,
    "compute_stats": compute_stats,
    "echo_test": echo_test,
    "health": health,
}
