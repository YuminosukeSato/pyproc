"""Serve a worker's requests without retaining a mutable current connection."""

from __future__ import annotations

import inspect
import logging
import os
from contextlib import suppress
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, Final

from ._endpoints import METHODS
from ._final import FinalFields
from ._transport import FramedConnection, UnixListener
from .cancellation import CancellationError, CancellationManager
from .codec import Codec, get_codec
from .tracing import WorkerTracing, get_tracing

if TYPE_CHECKING:
    import socket

_logger: Final = logging.getLogger(__name__)


@dataclass(frozen=True, eq=False, repr=False)
class _Dispatcher:
    """Keep request tracking and tracing bound to the same worker."""

    tracing: Final[WorkerTracing] = field(default_factory=get_tracing)
    cancellations: Final[CancellationManager] = field(default_factory=CancellationManager)

    def dispatch(self, message: dict[str, Any]) -> dict[str, Any] | None:
        """Accept wrapped requests, cancellations and the legacy request format."""
        if not isinstance(message, dict) or "type" not in message:
            return self.__request(message)
        message_type: Final = message["type"]
        payload: Final = message.get("payload", {})
        if message_type == "request":
            return self.__request(payload)
        if message_type == "cancellation":
            self.cancellations.cancel_request(
                payload.get("id", 0),
                payload.get("reason", "context cancelled"),
            )
        else:
            _logger.warning("Unknown message type")
        return None

    def __request(self, request: dict[str, Any]) -> dict[str, Any]:
        request_id: Final = request.get("id", 0)
        method: Final = request.get("method", "")
        handler: Final = METHODS.get(method)
        if handler is None:
            return {"id": request_id, "ok": False, "error": f"Method '{method}' not found"}

        with (
            self.tracing.trace_request(request) as span,
            self.cancellations.track_request(request_id) as cancel_event,
        ):
            try:
                body: Final = request.get("body", {})
                accepts_event: Final = "cancel_event" in inspect.signature(handler).parameters
                result: Final = (
                    handler(body, cancel_event=cancel_event) if accepts_event else handler(body)
                )
                response: Final[dict[str, Any]] = {"id": request_id, "ok": True, "body": result}
                self.tracing.add_response_headers(response)
                return response
            except CancellationError as exc:
                return {"id": request_id, "ok": False, "error": f"Cancelled: {exc.reason}"}
            except Exception as exc:
                # The legacy protocol includes the exception text. Keep it out of logs.
                _logger.error("Worker method failed for request %s", request_id)
                if span:
                    span.record_exception(exc)
                return {"id": request_id, "ok": False, "error": str(exc)}


class Worker(FinalFields):
    """Run one application worker. Connection state lives only for a single client."""

    __slots__ = ("__codec", "__dispatcher", "__listener")

    __listener: Final[UnixListener]
    __codec: Final[Codec]
    __dispatcher: Final[_Dispatcher]

    def __init__(self, socket_path: str, codec_type: str = "auto") -> None:
        self.__listener = UnixListener(socket_path)
        self.__codec = get_codec(codec_type)
        self.__dispatcher = _Dispatcher()
        _logger.info("Using codec: %s", self.__codec.name)

    @classmethod
    def from_environment(cls, socket_path: str | None, codec_type: str) -> Worker:
        """Resolve the socket and codec once when starting a new worker."""
        path: Final = os.environ.get("PYPROC_SOCKET_PATH") if socket_path is None else socket_path
        if path is None or (socket_path is None and not path):
            raise ValueError("Socket path must be provided or set in PYPROC_SOCKET_PATH")
        selected_codec: Final = os.environ.get("PYPROC_CODEC_TYPE") or codec_type
        return cls(path, selected_codec)

    @property
    def socket_path(self) -> str:
        """The path selected during construction."""
        return self.__listener.path

    @property
    def codec(self) -> Codec:
        """The encoding shared by this worker's connections."""
        return self.__codec

    @property
    def tracing(self) -> WorkerTracing:
        """The worker's tracing provider."""
        return self.__dispatcher.tracing

    @property
    def cancellation_manager(self) -> CancellationManager:
        """The request tracker owned by this worker."""
        return self.__dispatcher.cancellations

    def start(self) -> None:
        """Listen for clients and close each accepted socket on every exit path."""
        with self.__listener.bind() as listener:
            _logger.info("Worker listening on %s", self.socket_path)
            while True:
                try:
                    self.__accept_client(listener)
                except KeyboardInterrupt:
                    _logger.info("Worker shutting down")
                    return
                except Exception:
                    _logger.exception("Connection error")

    def __accept_client(self, listener: socket.socket) -> None:
        """Keep the accepted socket local to this client's lifetime."""
        client_socket: Final = listener.accept()[0]
        with client_socket:
            self.handle_connection(FramedConnection(client_socket, self.__codec))

    def handle_connection(self, channel: FramedConnection) -> None:
        """Serve one caller-owned connection until EOF or a framing error.

        Args:
            channel: The stream and codec for this client only.

        """
        while True:
            try:
                if not self.__process_frame(channel):
                    return
            except BrokenPipeError:
                _logger.debug("Client closed the connection during a response")
                return
            except Exception as exc:
                _logger.error("Error handling request")
                with suppress(Exception):
                    channel.send_response({"id": 0, "ok": False, "error": str(exc)})
                return

    def __process_frame(self, channel: FramedConnection) -> bool:
        encoded_message: Final = channel.read_message()
        if encoded_message is None:
            return False
        message: Final = channel.codec.decode(encoded_message)
        response: Final = self.__dispatcher.dispatch(message)
        if response is not None:
            channel.send_response(response)
        return True
