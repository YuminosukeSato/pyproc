"""pyproc_worker - Python worker for pyproc.

This module implements the Python side of the pyproc protocol,
allowing Python functions to be exposed and called from Go.
"""

from __future__ import annotations

import inspect
import logging
import os
import socket
import struct
import sys
import traceback
from pathlib import Path
from typing import Any, Callable, TypeVar

from .cancellation import CancellationError, CancellationManager
from .codec import Codec, get_codec
from .tracing import get_tracing

# Setup logging
logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s - %(name)s - %(levelname)s - %(message)s",
    stream=sys.stderr,
)
logger = logging.getLogger(__name__)

# Registry for exposed functions
_exposed_functions: dict[str, Callable[..., Any]] = {}
_ExposedFunc = TypeVar("_ExposedFunc", bound=Callable[..., Any])


def expose(func: _ExposedFunc) -> _ExposedFunc:
    """Expose a Python function to Go.

    Usage:
        @expose
        def my_function(req):
            return {"result": req["input"] * 2}
    """
    func_name = getattr(func, "__name__", repr(func))
    _exposed_functions[func_name] = func
    logger.debug("Exposed function: %s", func_name)
    return func


# Must match framing.DefaultMaxFrameSize on the Go side.
MAX_FRAME_SIZE = 10 * 1024 * 1024

# Upper bound for a single recv(), which allocates its buffer up front.
_RECV_CHUNK_SIZE = 256 * 1024


class FramedConnection:
    """Handles framed message communication over a socket."""

    def __init__(
        self,
        conn: socket.socket,
        codec: Codec | None = None,
        max_frame_size: int = MAX_FRAME_SIZE,
    ) -> None:
        self.conn = conn
        self.codec = codec or get_codec("auto")
        self.max_frame_size = max_frame_size

    def read_message(self) -> bytes | None:
        """Read a framed message from the socket.

        Returns:
            The message body, or None if the peer closed the connection
            between messages.

        Raises:
            ValueError: If the announced length exceeds the frame size limit.
            RuntimeError: If the connection is closed in the middle of a frame.

        """
        # Read 4-byte length header
        length_bytes = self._read_exact(4)
        if length_bytes is None:
            return None

        # Parse length (big-endian)
        length = struct.unpack(">I", length_bytes)[0]
        if length > self.max_frame_size:
            msg = f"Frame size {length} exceeds max frame size {self.max_frame_size}"
            raise ValueError(msg)

        # Read message body
        message = self._read_exact(length)
        if not message:
            msg = "Failed to read complete message"
            raise RuntimeError(msg)

        return message

    def write_message(self, data: bytes) -> None:
        """Write a framed message to the socket.

        Args:
            data: Message body.

        Raises:
            ValueError: If the message exceeds the frame size limit.

        """
        # Write 4-byte length header (big-endian)
        length = len(data)
        if length > self.max_frame_size:
            msg = f"Message size {length} exceeds max frame size {self.max_frame_size}"
            raise ValueError(msg)
        self.conn.sendall(struct.pack(">I", length))

        # Write message body
        self.conn.sendall(data)

    def _read_exact(self, n: int) -> bytes | None:
        """Read exactly n bytes from the socket.

        Args:
            n: Number of bytes to read.

        Returns:
            The bytes, or None if the peer closed before sending any.

        Raises:
            RuntimeError: If the peer closed after sending only part of them.

        """
        data = bytearray()
        while len(data) < n:
            chunk = self.conn.recv(min(n - len(data), _RECV_CHUNK_SIZE))
            if not chunk:
                if not data:
                    return None
                msg = f"Connection closed after {len(data)} of {n} bytes"
                raise RuntimeError(msg)
            data += chunk
        return bytes(data)


def _bind_socket(socket_path: str) -> socket.socket:
    """Create the worker's listening socket.

    The socket never grants access to other users, whatever the umask. The
    umask can only narrow the result further, it is never widened.

    Args:
        socket_path: Path to the Unix domain socket.

    Returns:
        A listening Unix domain socket.

    Raises:
        FileExistsError: If the path exists and is not a socket.

    """
    path = Path(socket_path)
    if path.is_socket() and not path.is_symlink():
        path.unlink()
    elif path.exists() or path.is_symlink():
        msg = f"Refusing to replace {socket_path}: not a socket"
        raise FileExistsError(msg)

    sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    old_umask = os.umask(0o777)
    try:
        os.umask(old_umask | 0o117)
        sock.bind(socket_path)
    except OSError:
        sock.close()
        raise
    finally:
        os.umask(old_umask)

    # Connections are served one at a time, so health probes wait in the backlog
    sock.listen(socket.SOMAXCONN)
    return sock


class Worker:
    """Main worker class that handles requests from Go."""

    def __init__(self, socket_path: str, codec_type: str = "auto") -> None:
        self.socket_path = socket_path
        self.codec = get_codec(codec_type)
        self.conn = None
        self.framed_conn = None
        self.tracing = get_tracing()
        self.cancellation_manager = CancellationManager()
        logger.info("Using codec: %s", self.codec.name)

    def start(self) -> None:
        """Start the worker and listen for requests."""
        sock = _bind_socket(self.socket_path)

        logger.info("Worker listening on %s", self.socket_path)

        while True:
            try:
                # Accept connection
                conn, _ = sock.accept()
                self.conn = conn
                self.framed_conn = FramedConnection(conn, self.codec)

                logger.info("Accepted connection")

                # Handle requests on this connection
                self._handle_connection()

            except KeyboardInterrupt:
                logger.info("Worker shutting down")
                break
            except Exception:
                logger.exception("Connection error")
                if self.conn:
                    self.conn.close()

    def _handle_connection(self) -> None:
        """Handle requests on the current connection."""
        current_request_id = None
        while True:
            try:
                # Read message
                message = self.framed_conn.read_message()
                if not message:
                    logger.info("Connection closed by client")
                    # If we have an active request, mark it as cancelled
                    if current_request_id is not None:
                        self.cancellation_manager.cancel_request(
                            current_request_id,
                            "connection closed",
                        )
                        current_request_id = None
                    break

                # Parse message
                msg_data = self.framed_conn.codec.decode(message)

                # Check if it's a wrapped message with type
                if isinstance(msg_data, dict) and "type" in msg_data:
                    msg_type = msg_data.get("type")
                    payload = msg_data.get("payload", {})

                    if msg_type == "cancellation":
                        # Handle cancellation message
                        self._handle_cancellation(payload)
                        continue  # No response needed for cancellation
                    if msg_type == "request":
                        request = payload
                    else:
                        logger.warning(f"Unknown message type: {msg_type}")
                        continue
                else:
                    # Legacy format - treat as request
                    request = msg_data

                # Never log the body, it may contain user data
                logger.debug("Received request %s: %s", request.get("id"), request.get("method"))

                # Track current request ID for cancellation
                current_request_id = request.get("id", 0)

                # Process request
                response = self._process_request(request)

                # Clear current request ID after processing
                current_request_id = None

                # Send response in legacy format for now
                # NOTE: Will switch to wrapped format once Go side is updated
                self.framed_conn.write_message(self._encode_response(response))

            except BrokenPipeError:
                # Connection closed due to cancellation - this is expected behavior
                logger.debug(
                    "Connection closed by client during response (likely due to cancellation)",
                )
                break
            except Exception as e:
                logger.exception("Error handling request")
                # Try to send error response
                try:
                    error_response = {"id": 0, "ok": False, "error": str(e)}
                    response_bytes = self.framed_conn.codec.encode(error_response)
                    self.framed_conn.write_message(response_bytes)
                except Exception:  # noqa: S110
                    pass
                break

    def _encode_response(self, response: dict[str, Any]) -> bytes:
        """Encode a response, replacing one that is too large with an error.

        The Go side drops the connection on an oversized frame, which would
        hide the reason from the caller.

        Args:
            response: Response to encode.

        Returns:
            The encoded response or error.

        """
        codec = self.framed_conn.codec
        limit = self.framed_conn.max_frame_size
        data = codec.encode(response)
        if len(data) <= limit:
            return data
        error = f"Response size {len(data)} exceeds max frame size {limit}"
        return codec.encode({"id": response.get("id", 0), "ok": False, "error": error})

    def _process_request(self, request: dict[str, Any]) -> dict[str, Any]:
        """Process a single request and return a response."""
        req_id = request.get("id", 0)
        method = request.get("method", "")
        body = request.get("body", {})

        # Check if method is exposed
        if method not in _exposed_functions:
            return {"id": req_id, "ok": False, "error": f"Method '{method}' not found"}

        # Create tracing context for this request
        with (
            self.tracing.trace_request(request) as span,
            self.cancellation_manager.track_request(req_id) as cancel_event,
        ):
            try:
                # Call the exposed function
                func = _exposed_functions[method]

                # Check if function accepts cancel_event parameter
                sig = inspect.signature(func)
                if "cancel_event" in sig.parameters:
                    # Function supports cancellation
                    result = func(body, cancel_event=cancel_event)
                else:
                    # Function doesn't support cancellation, just call it
                    result = func(body)

                response = {"id": req_id, "ok": True, "body": result}

                # Add trace headers to response
                self.tracing.add_response_headers(response)

                return response

            except CancellationError as e:
                # Request was cancelled
                logger.info(f"Request {req_id} cancelled: {e.reason}")
                return {"id": req_id, "ok": False, "error": f"Cancelled: {e.reason}"}

            except Exception as e:
                # Capture the full traceback for debugging
                tb = traceback.format_exc()
                logger.exception("Error in method '%s': %s", method, tb)

                if span:
                    # Record exception in span
                    span.record_exception(e)

                return {"id": req_id, "ok": False, "error": str(e)}

    def _handle_cancellation(self, cancellation_msg: dict[str, Any]) -> None:
        """Handle a cancellation message from Go.

        Args:
            cancellation_msg: Cancellation message with 'id' and 'reason' fields

        """
        req_id = cancellation_msg.get("id", 0)
        reason = cancellation_msg.get("reason", "context cancelled")

        logger.info(f"Received cancellation for request {req_id}: {reason}")

        # Cancel the request
        self.cancellation_manager.cancel_request(req_id, reason)


def run_worker(socket_path: str | None = None, codec_type: str = "auto") -> None:
    """Run the worker with the specified socket path.

    Args:
        socket_path: Path to the Unix domain socket.
                    If not provided, uses environment variable PYPROC_SOCKET_PATH.
        codec_type: Type of codec to use ("auto", "json", "orjson", "msgspec", "msgpack")
                   "auto" uses msgspec, or the standard library without it.

    """
    if socket_path is None:
        socket_path = os.environ.get("PYPROC_SOCKET_PATH")
        if not socket_path:
            msg = "Socket path must be provided or set in PYPROC_SOCKET_PATH"
            raise ValueError(msg)

    # Check for codec type from environment variable
    env_codec = os.environ.get("PYPROC_CODEC_TYPE")
    if env_codec:
        codec_type = env_codec

    worker = Worker(socket_path, codec_type)
    worker.start()


# Health check method (always available)
@expose
def health(_req):
    """Health check endpoint."""
    return {"status": "healthy", "pid": os.getpid()}
