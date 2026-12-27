#!/usr/bin/env python3
"""Basic example worker for pyproc."""

from __future__ import annotations

import sys
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Final

# Use the local package when running directly from the checkout.
sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "worker" / "python"))

from pyproc_worker import expose, run_worker


@dataclass(frozen=True)
class _Multiplier:
    """Use the same model for individual, batched and delayed predictions."""

    __factor: Final[int] = 2
    __name: Final[str] = "simple-multiplier"
    __confidence: Final[float] = 0.99

    def apply(self, input_value: float) -> float:
        """Scale one input value."""
        return input_value * self.__factor

    def predict(self, input_value: float) -> dict[str, float | str]:
        """Include the model's identity and confidence in a prediction."""
        return {
            "result": self.apply(input_value),
            "model": self.__name,
            "confidence": self.__confidence,
        }


@dataclass(frozen=True)
class _TextTransformation:
    """Keep the original text available alongside its transformation."""

    __original_text: Final[str]
    __operation: Final[str]

    def __transform(self) -> str:
        """Leave the text unchanged for unknown operations."""
        if self.__operation == "upper":
            return self.__original_text.upper()
        if self.__operation == "lower":
            return self.__original_text.lower()
        if self.__operation == "reverse":
            return self.__original_text[::-1]
        return self.__original_text

    def response(self) -> dict[str, str | int]:
        """Return the field names expected by the Go caller."""
        return {
            "transformed_text": self.__transform(),
            "word_count": len(self.__original_text.split()),
            "original": self.__original_text,
            "operation": self.__operation,
        }


_MODEL: Final = _Multiplier()


@expose
def predict(req: dict[str, Any]) -> dict[str, float | str]:
    """Predict a result for a single value."""
    return _MODEL.predict(req.get("value", 0))


@expose
def process_batch(req: dict[str, Any]) -> dict[str, Any]:
    """Double each input and return the results with their count and sum."""
    input_values: Final = req.get("values", ())
    doubled_values: Final = [_MODEL.apply(value) for value in input_values]
    return {
        "results": doubled_values,
        "count": len(doubled_values),
        "sum": sum(doubled_values),
    }


@expose
def transform_text(req: dict[str, str]) -> dict[str, str | int]:
    """Apply the requested text operation, defaulting to upper case."""
    original_text: Final = req.get("text", "")
    operation: Final = req.get("operation", "upper")
    return _TextTransformation(original_text, operation).response()


@expose
def compute_stats(req: dict[str, list[float]]) -> dict[str, float]:
    """Return summary statistics, using zeros for empty input."""
    numbers: Final = req.get("numbers", [])
    if not numbers:
        return {"count": 0, "mean": 0, "min": 0, "max": 0, "sum": 0}

    total: Final = sum(numbers)
    return {
        "count": len(numbers),
        "mean": total / len(numbers),
        "min": min(numbers),
        "max": max(numbers),
        "sum": total,
    }


@expose
def echo_worker_id(req: dict[str, Any]) -> dict[str, Any]:
    """Echo the request with a timestamp for round-robin testing."""
    return {"echo": req, "timestamp": time.time()}


@expose
def slow_process(req: dict[str, float]) -> dict[str, float]:
    """Delay a prediction to simulate backpressure."""
    sleep_seconds: Final = req.get("sleep", 0.1)
    time.sleep(sleep_seconds)
    return {"result": _MODEL.apply(req.get("value", 0)), "duration": sleep_seconds}


if __name__ == "__main__":
    socket_path: Final = sys.argv[1] if len(sys.argv) > 1 else None
    run_worker(socket_path)
