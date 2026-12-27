"""Unix sockets and bounded, length-prefixed messages."""

from __future__ import annotations

import os
import socket
import struct
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Final

from ._final import FinalFields
from .codec import Codec, get_codec

# Keep this in sync with framing.DefaultMaxFrameSize in Go.
MAX_FRAME_SIZE: Final = 10 * 1024 * 1024
_MAX_RECV_BYTES: Final = 256 * 1024
_LENGTH: Final = struct.Struct(">I")


class FramedConnection(FinalFields):
    """A single stream with a fixed codec and payload limit."""

    __slots__ = ("__codec", "__conn", "__max_frame_size")

    __conn: Final[socket.socket]
    __codec: Final[Codec]
    __max_frame_size: Final[int]

    def __init__(
        self,
        conn: socket.socket,
        codec: Codec | None = None,
        max_frame_size: int = MAX_FRAME_SIZE,
    ) -> None:
        self.__conn = conn
        self.__codec = codec if codec is not None else get_codec("auto")
        self.__max_frame_size = max_frame_size

    @property
    def conn(self) -> socket.socket:
        """The stream owned by the caller."""
        return self.__conn

    @property
    def codec(self) -> Codec:
        """Codec selected when the connection was created."""
        return self.__codec

    @property
    def max_frame_size(self) -> int:
        """Maximum payload in bytes, excluding the length prefix."""
        return self.__max_frame_size

    def read_message(self) -> bytes | None:
        """Read a bounded frame, returning None only between messages.

        Raises:
            ValueError: The announced size exceeds the payload limit.
            RuntimeError: The stream closed during a frame.

        """
        length_prefix: Final = self.__read_exact_bytes(_LENGTH.size)
        if length_prefix is None:
            return None

        payload_size: Final = _LENGTH.unpack(length_prefix)[0]
        if payload_size > self.__max_frame_size:
            raise ValueError(
                f"Frame size {payload_size} exceeds max frame size {self.__max_frame_size}",
            )
        payload: Final = self.__read_exact_bytes(payload_size)
        if not payload:
            raise RuntimeError("Failed to read complete message")
        return payload

    def write_message(self, data: bytes) -> None:
        """Write the length prefix followed by a complete message.

        Args:
            data: Encoded message body.

        Raises:
            ValueError: The message is too large to send.

        """
        payload_size: Final = len(data)
        if payload_size > self.__max_frame_size:
            raise ValueError(
                f"Message size {payload_size} exceeds max frame size {self.__max_frame_size}",
            )
        self.__conn.sendall(_LENGTH.pack(payload_size))
        self.__conn.sendall(data)

    def send_response(self, response: dict[str, Any]) -> None:
        """Preserve the request ID and the connection when a result is too large."""
        encoded: Final = self.__codec.encode(response)
        if len(encoded) <= self.__max_frame_size:
            self.write_message(encoded)
            return
        error: Final = (
            f"Response size {len(encoded)} exceeds max frame size {self.__max_frame_size}"
        )
        self.write_message(
            self.__codec.encode({"id": response.get("id", 0), "ok": False, "error": error}),
        )

    def __read_exact_bytes(self, byte_count: int) -> bytes | None:
        """Bound individual allocations and distinguish clean EOF from a short frame."""
        received: Final = bytearray()
        while len(received) < byte_count:
            if not self.__append_chunk(received, byte_count):
                if not received:
                    return None
                raise RuntimeError(f"Connection closed after {len(received)} of {byte_count} bytes")
        return bytes(received)

    def __append_chunk(self, received: bytearray, byte_count: int) -> bool:
        """Append a bounded chunk and report whether the stream supplied any bytes."""
        remaining: Final = byte_count - len(received)
        chunk: Final = self.__conn.recv(min(remaining, _MAX_RECV_BYTES))
        if not chunk:
            return False
        received.extend(chunk)
        return True


@dataclass(frozen=True)
class UnixListener:
    """Own the path and permissions for a worker's Unix socket."""

    path: Final[str]

    def bind(self) -> socket.socket:
        """Open a listening socket without widening the current process umask.

        Returns:
            A listening socket that the caller must close.

        Raises:
            FileExistsError: A file or symbolic link occupies the socket path.

        """
        socket_file: Final = Path(self.path)
        if socket_file.is_socket() and not socket_file.is_symlink():
            socket_file.unlink()
        elif socket_file.exists() or socket_file.is_symlink():
            raise FileExistsError(f"Refusing to replace {self.path}: not a socket")

        listener: Final = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            self.__bind_restricted(listener)
            listener.listen(socket.SOMAXCONN)
        except OSError:
            listener.close()
            raise
        return listener

    def __bind_restricted(self, listener: socket.socket) -> None:
        previous_umask: Final = os.umask(0o777)
        try:
            os.umask(previous_umask | 0o117)
            listener.bind(self.path)
        finally:
            os.umask(previous_umask)
