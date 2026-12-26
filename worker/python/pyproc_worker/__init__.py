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
        def double_value(request_body):
            return {"result": request_body["input"] * 2}
    """
    func_name = getattr(func, "__name__", repr(func))
    _exposed_functions[func_name] = func
    logger.info("Exposed function: %s", func_name)
    return func


# Must match framing.DefaultMaxFrameSize on the Go side.
MAX_FRAME_SIZE = 10 * 1024 * 1024

# Upper bound for a single recv(), which allocates its buffer up front.
_MAX_RECV_BYTES = 256 * 1024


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
        length_prefix = self._read_exact_bytes(4)
        if length_prefix is None:
            return None

        # Parse length (big-endian)
        frame_size = struct.unpack(">I", length_prefix)[0]
        if frame_size > self.max_frame_size:
            error_message = f"Frame size {frame_size} exceeds max frame size {self.max_frame_size}"
            raise ValueError(error_message)

        # Read message body
        message_body = self._read_exact_bytes(frame_size)
        if not message_body:
            error_message = "Failed to read complete message"
            raise RuntimeError(error_message)

        return message_body

    def write_message(self, data: bytes) -> None:
        """Write a framed message to the socket.

        Args:
            data: Message body.

        Raises:
            ValueError: If the message exceeds the frame size limit.

        """
        # Write 4-byte length header (big-endian)
        frame_size = len(data)
        if frame_size > self.max_frame_size:
            error_message = (
                f"Message size {frame_size} exceeds max frame size {self.max_frame_size}"
            )
            raise ValueError(error_message)
        self.conn.sendall(struct.pack(">I", frame_size))

        # Write message body
        self.conn.sendall(data)

    def _read_exact_bytes(self, byte_count: int) -> bytes | None:
        """Read the requested number of bytes from the socket.

        Args:
            byte_count: Number of bytes to read.

        Returns:
            The bytes, or None if the peer closed before sending any.

        Raises:
            RuntimeError: If the peer closed after sending only part of them.

        """
        received_bytes = bytearray()
        while len(received_bytes) < byte_count:
            chunk = self.conn.recv(min(byte_count - len(received_bytes), _MAX_RECV_BYTES))
            if not chunk:
                if not received_bytes:
                    return None
                error_message = (
                    f"Connection closed after {len(received_bytes)} of {byte_count} bytes"
                )
                raise RuntimeError(error_message)
            received_bytes += chunk
        return bytes(received_bytes)


def _bind_worker_socket(socket_path: str) -> socket.socket:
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
    socket_file = Path(socket_path)
    if socket_file.is_socket() and not socket_file.is_symlink():
        socket_file.unlink()
    elif socket_file.exists() or socket_file.is_symlink():
        error_message = f"Refusing to replace {socket_path}: not a socket"
        raise FileExistsError(error_message)

    listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    previous_umask = os.umask(0o777)
    try:
        os.umask(previous_umask | 0o117)
        listener.bind(socket_path)
    except OSError:
        listener.close()
        raise
    finally:
        os.umask(previous_umask)

    # Connections are served one at a time, so health probes wait in the backlog
    listener.listen(socket.SOMAXCONN)
    return listener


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
        listener = _bind_worker_socket(self.socket_path)

        logger.info("Worker listening on %s", self.socket_path)

        while True:
            try:
                # Accept connection
                client_socket, _ = listener.accept()
                self.conn = client_socket
                self.framed_conn = FramedConnection(client_socket, self.codec)

                logger.info("Accepted connection")

                # Handle requests on this connection
                self._serve_client()

            except KeyboardInterrupt:
                logger.info("Worker shutting down")
                break
            except Exception:
                logger.exception("Connection error")
                if self.conn:
                    self.conn.close()

    def _serve_client(self) -> None:
        """Handle requests on the current connection."""
        active_request_id = None
        while True:
            try:
                # Read message
                frame_body = self.framed_conn.read_message()
                if not frame_body:
                    logger.info("Connection closed by client")
                    # If we have an active request, mark it as cancelled
                    if active_request_id is not None:
                        self.cancellation_manager.cancel_request(
                            active_request_id,
                            "connection closed",
                        )
                        active_request_id = None
                    break

                # Parse message
                decoded_message = self.framed_conn.codec.decode(frame_body)

                # Check if it's a wrapped message with type
                if isinstance(decoded_message, dict) and "type" in decoded_message:
                    message_type = decoded_message.get("type")
                    payload = decoded_message.get("payload", {})

                    if message_type == "cancellation":
                        # Handle cancellation message
                        self._cancel_request(payload)
                        continue  # No response needed for cancellation
                    if message_type == "request":
                        request = payload
                    else:
                        logger.warning(f"Unknown message type: {message_type}")
                        continue
                else:
                    # Legacy format - treat as request
                    request = decoded_message

                # Never log the body, it may contain user data
                logger.debug("Received request %s: %s", request.get("id"), request.get("method"))

                # Track current request ID for cancellation
                active_request_id = request.get("id", 0)

                # Process request
                response = self._dispatch_request(request)

                # Clear current request ID after processing
                active_request_id = None

                # Send response in legacy format for now
                # NOTE: Will switch to wrapped format once Go side is updated
                self.framed_conn.write_message(self._encode_response_for_frame(response))

            except BrokenPipeError:
                # Connection closed due to cancellation - this is expected behavior
                logger.debug(
                    "Connection closed by client during response (likely due to cancellation)",
                )
                break
            except Exception as request_error:
                logger.exception("Error handling request")
                # Try to send error response
                try:
                    error_response = {"id": 0, "ok": False, "error": str(request_error)}
                    encoded_error = self.framed_conn.codec.encode(error_response)
                    self.framed_conn.write_message(encoded_error)
                except Exception:  # noqa: S110
                    pass
                break

    def _encode_response_for_frame(self, response: dict[str, Any]) -> bytes:
        """Encode a response, replacing one that is too large with an error.

        The Go side drops the connection on an oversized frame, which would
        hide the reason from the caller.

        Args:
            response: Response to encode.

        Returns:
            The encoded response or error.

        """
        codec = self.framed_conn.codec
        max_frame_size = self.framed_conn.max_frame_size
        encoded_response = codec.encode(response)
        if len(encoded_response) <= max_frame_size:
            return encoded_response
        error_message = (
            f"Response size {len(encoded_response)} exceeds max frame size {max_frame_size}"
        )
        return codec.encode({"id": response.get("id", 0), "ok": False, "error": error_message})

    def _dispatch_request(self, request: dict[str, Any]) -> dict[str, Any]:
        """Process a single request and return a response."""
        request_id = request.get("id", 0)
        method_name = request.get("method", "")
        request_body = request.get("body", {})

        # Check if method is exposed
        if method_name not in _exposed_functions:
            return {"id": request_id, "ok": False, "error": f"Method '{method_name}' not found"}

        # Create tracing context for this request
        with (
            self.tracing.trace_request(request) as request_span,
            self.cancellation_manager.track_request(request_id) as cancel_event,
        ):
            try:
                # Call the exposed function
                handler = _exposed_functions[method_name]

                # Check if function accepts cancel_event parameter
                handler_signature = inspect.signature(handler)
                if "cancel_event" in handler_signature.parameters:
                    # Function supports cancellation
                    response_body = handler(request_body, cancel_event=cancel_event)
                else:
                    # Function doesn't support cancellation, just call it
                    response_body = handler(request_body)

                response = {"id": request_id, "ok": True, "body": response_body}

                # Add trace headers to response
                self.tracing.add_response_headers(response)

                return response

            except CancellationError as cancellation:
                # Request was cancelled
                logger.info(f"Request {request_id} cancelled: {cancellation.reason}")
                return {"id": request_id, "ok": False, "error": f"Cancelled: {cancellation.reason}"}

            except Exception as handler_error:
                # Capture the full traceback for debugging
                handler_traceback = traceback.format_exc()
                logger.exception("Error in method '%s': %s", method_name, handler_traceback)

                if request_span:
                    # Record exception in span
                    request_span.record_exception(handler_error)

                return {"id": request_id, "ok": False, "error": str(handler_error)}

    def _cancel_request(self, cancellation_payload: dict[str, Any]) -> None:
        """Handle a cancellation message from Go.

        Args:
            cancellation_payload: Cancellation message with 'id' and 'reason' fields

        """
        request_id = cancellation_payload.get("id", 0)
        cancellation_reason = cancellation_payload.get("reason", "context cancelled")

        logger.info(f"Received cancellation for request {request_id}: {cancellation_reason}")

        # Cancel the request
        self.cancellation_manager.cancel_request(request_id, cancellation_reason)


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
            error_message = "Socket path must be provided or set in PYPROC_SOCKET_PATH"
            raise ValueError(error_message)

    # Check for codec type from environment variable
    codec_override = os.environ.get("PYPROC_CODEC_TYPE")
    if codec_override:
        codec_type = codec_override

    worker = Worker(socket_path, codec_type)
    worker.start()


# Health check method (always available)
@expose
def health(_req):
    """Health check endpoint."""
    return {"status": "healthy", "pid": os.getpid()}
