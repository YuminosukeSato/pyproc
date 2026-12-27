"""Exercise the installed worker package through its public entry points."""

import time
from typing import Any

from pyproc_worker import expose, run_worker


class _ContractWorker:
    """Methods used by the Go integration and upgrade checks."""

    @staticmethod
    @expose
    def echo(request_payload: dict[str, Any]) -> dict[str, Any]:
        """Return a structured request unchanged.

        Args:
            request_payload: Object decoded by the worker.

        Returns:
            The same object for comparison by the Go client.

        """
        return request_payload

    @staticmethod
    @expose
    def square(operand: int) -> int:
        """Square a nonnegative integer.

        Args:
            operand: Operand supplied by the caller.

        Returns:
            The square of the operand.

        Raises:
            ValueError: If the operand is negative.

        """
        if operand < 0:
            raise ValueError("negative operand")
        return operand * operand

    @staticmethod
    @expose
    def delayed(late_reply: int) -> int:
        """Finish after the caller's deadline.

        Args:
            late_reply: Value for the late response.

        Returns:
            The original value.

        """
        time.sleep(0.5)
        return late_reply


if __name__ == "__main__":
    run_worker()
