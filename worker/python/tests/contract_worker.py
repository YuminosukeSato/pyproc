"""Exercise the installed worker package through its public entry points."""

import time
from typing import Any

from pyproc_worker import expose, run_worker


@expose
def echo(body: dict[str, Any]) -> dict[str, Any]:
    """Return a structured request unchanged.

    Args:
        body: Object decoded by the worker.

    Returns:
        The same object for comparison by the Go client.

    """
    return body


@expose
def square(value: int) -> int:
    """Square a nonnegative integer.

    Args:
        value: Operand supplied by the caller.

    Returns:
        The square of the operand.

    Raises:
        ValueError: If the operand is negative.

    """
    if value < 0:
        raise ValueError("negative operand")
    return value * value


@expose
def delayed(value: int) -> int:
    """Finish after the caller's deadline.

    Args:
        value: Value for the late response.

    Returns:
        The original value.

    """
    time.sleep(0.5)
    return value


if __name__ == "__main__":
    run_worker()
