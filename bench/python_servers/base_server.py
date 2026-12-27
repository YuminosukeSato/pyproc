#!/usr/bin/env python3
"""Common workloads and Unix socket lifecycle for RPC benchmarks."""

from __future__ import annotations

import socket
import statistics
import threading
import time
from abc import ABC, abstractmethod
from collections.abc import Callable, Mapping
from pathlib import Path
from types import MappingProxyType
from typing import Any, Final, Generic, TypeVar

Response = dict[str, Any]


class BenchmarkMethods:
    """Provide identical benchmark methods across all three protocols."""

    @staticmethod
    def predict(params: Any) -> Response:
        """Multiply the first input value by two."""
        input_value: Final = (
            params.get("value", 0)
            if isinstance(params, dict)
            else BenchmarkMethods.__positional_value(params)
        )
        return {
            "result": input_value * 2,
            "model": "simple-multiplier",
            "confidence": 0.99,
        }

    @staticmethod
    def __positional_value(params: Any) -> Any:
        """Accept numeric arguments and the first item of a positional request."""
        if isinstance(params, (list, tuple)) and params:
            first: Final = params[0]
            return first.get("value", 0) if isinstance(first, dict) else first
        return params if isinstance(params, (int, float)) else 0

    @staticmethod
    def process_batch(params: Any) -> Response:
        """Double a batch while preserving the caller's metadata."""
        input_values: Final = (
            params.get("values", [])
            if isinstance(params, dict)
            else (params if isinstance(params, list) else [])
        )
        metadata: Final = params.get("metadata", {}) if isinstance(params, dict) else {}
        doubled_values: Final = [value * 2 for value in input_values]
        return {
            "results": doubled_values,
            "count": len(doubled_values),
            "sum": sum(doubled_values),
            "metadata": metadata,
        }

    @staticmethod
    def compute_stats(params: Any) -> Response:
        """Compute the requested statistics for a list of numbers."""
        numbers: Final = (
            params.get("numbers", [])
            if isinstance(params, dict)
            else (params if isinstance(params, list) else [])
        )
        stat_options: Final = (
            params.get("options", {}) if isinstance(params, dict) else {}
        )
        if not numbers:
            return {"count": 0, "mean": 0, "min": 0, "max": 0, "sum": 0}

        summary: Final[Response] = {
            "count": len(numbers),
            "mean": statistics.mean(numbers),
            "min": min(numbers),
            "max": max(numbers),
            "sum": sum(numbers),
        }
        if stat_options.get("compute_variance"):
            summary["variance"] = (
                statistics.variance(numbers) if len(numbers) > 1 else 0
            )
        if stat_options.get("compute_std_dev"):
            summary["std_dev"] = statistics.stdev(numbers) if len(numbers) > 1 else 0
        if stat_options.get("compute_median"):
            summary["median"] = statistics.median(numbers)
        return summary

    @staticmethod
    def echo_test(params: Any) -> Response:
        """Echo the request and current time."""
        return {"echo": params, "timestamp": time.time()}

    @staticmethod
    def health() -> Response:
        """Return the health status and current time."""
        return {"status": "healthy", "timestamp": time.time()}


predict: Final = BenchmarkMethods.predict
process_batch: Final = BenchmarkMethods.process_batch
compute_stats: Final = BenchmarkMethods.compute_stats
echo_test: Final = BenchmarkMethods.echo_test
health: Final = BenchmarkMethods.health

METHODS: Final[Mapping[str, Callable[..., Response]]] = MappingProxyType(
    {
        "predict": predict,
        "process_batch": process_batch,
        "compute_stats": compute_stats,
        "echo_test": echo_test,
        "health": health,
    }
)

_Request = TypeVar("_Request")
_Reply = TypeVar("_Reply")


class ThreadedRPCServer(ABC, Generic[_Request, _Reply]):
    """Run one connection per thread with a single owned Unix listener."""

    __slots__ = ("__listener", "__socket_path")

    def __init__(self, socket_path: str) -> None:
        """Keep the endpoint fixed across starts and stops."""
        self.__socket_path: Final = socket_path
        self.__listener: socket.socket | None = None

    @property
    def socket_path(self) -> str:
        """Return the configured Unix socket path."""
        return self.__socket_path

    @property
    def sock(self) -> socket.socket | None:
        """Return the active listener, if any."""
        return self.__listener

    @property
    def running(self) -> bool:
        """Return whether the server is accepting clients."""
        return self.__listener is not None

    @property
    @abstractmethod
    def protocol(self) -> str:
        """Return the protocol name used in status messages."""

    def __accept_client(self, listener: socket.socket) -> None:
        """Bind one accepted socket to its own serving thread."""
        client_socket: Final = listener.accept()[0]
        threading.Thread(
            target=self.handle_connection,
            args=(client_socket,),
            daemon=True,
        ).start()

    def start(self) -> None:
        """Accept connections until the listener stops."""
        path: Final = Path(self.socket_path)
        if path.is_socket():
            path.unlink()
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
            listener.bind(self.socket_path)
            try:
                self.__listener = listener
                path.chmod(0o660)
                listener.listen(5)
                print(f"{self.protocol} server listening on {self.socket_path}")
                while self.__listener is listener:
                    try:
                        self.__accept_client(listener)
                    except Exception as accept_error:
                        if self.running:
                            print(f"Error accepting connection: {accept_error}")
            finally:
                self.stop()

    def stop(self) -> None:
        """Close the listener and remove the socket file."""
        listener: Final = self.__listener
        if listener is not None:
            self.__listener = None
            listener.close()
            path: Final = Path(self.socket_path)
            if path.is_socket():
                path.unlink(missing_ok=True)

    def handle_connection(self, conn: socket.socket) -> None:
        """Serve sequential requests on a persistent client connection."""
        try:
            while request := self.read_message(conn):
                self.send_message(conn, self.process_request(request))
        except Exception as connection_error:
            print(f"Error handling connection: {connection_error}")
        finally:
            conn.close()

    @staticmethod
    def _receive_chunk(conn: socket.socket, buffer: bytearray, limit: int) -> bool:
        """Append up to limit bytes, returning False at EOF."""
        chunk: Final = conn.recv(limit)
        if not chunk:
            return False
        buffer.extend(chunk)
        return True

    @abstractmethod
    def read_message(self, conn: socket.socket) -> _Request | None:
        """Read one request, or return None at EOF."""

    @abstractmethod
    def process_request(self, request: _Request) -> _Reply:
        """Dispatch one request and return a protocol response."""

    @abstractmethod
    def send_message(self, conn: socket.socket, message: _Reply) -> None:
        """Encode and send one response."""
