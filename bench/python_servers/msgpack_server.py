#!/usr/bin/env python3
"""MessagePack-RPC benchmark server over a Unix domain socket."""

from __future__ import annotations

import socket
import struct
import sys
from typing import Any, Final

import msgpack

from base_server import METHODS, ThreadedRPCServer


class MessagePackRPCServer(ThreadedRPCServer[bytes, list[Any]]):
    """Handle length-prefixed MessagePack-RPC messages."""

    __slots__ = ()

    @property
    def protocol(self) -> str:
        """Return the server's protocol name."""
        return "MessagePack-RPC"

    def read_message(self, conn: socket.socket) -> bytes | None:
        """Read a four-byte big-endian length and its payload."""
        length_prefix: Final = self.recv_exact(conn, 4)
        if not length_prefix:
            return None
        frame_size: Final = struct.unpack(">I", length_prefix)[0]
        return self.recv_exact(conn, frame_size)

    def recv_exact(self, conn: socket.socket, n: int) -> bytes | None:
        """Receive exactly n bytes, or return None on early EOF."""
        received_bytes: Final = bytearray()
        while len(received_bytes) < n:
            if not self._receive_chunk(conn, received_bytes, n - len(received_bytes)):
                return None
        return bytes(received_bytes)

    def send_message(self, conn: socket.socket, message: list[Any]) -> None:
        """Send a MessagePack message with its length prefix."""
        encoded_message: Final = msgpack.packb(message)
        conn.sendall(struct.pack(">I", len(encoded_message)))
        conn.sendall(encoded_message)

    def process_request(self, data: bytes) -> list[Any]:
        """Return a MessagePack-RPC response with the original message ID."""
        try:
            request: Final = msgpack.unpackb(data, raw=False)
            if not isinstance(request, list) or len(request) != 4:
                return self.error_response(0, "Invalid request format")

            message_type: Final = request[0]
            message_id: Final = request[1]
            method_name: Final = request[2]
            method_params: Final = request[3]
            if message_type != 0:
                return self.error_response(message_id, "Invalid message type")

            try:
                handler: Final = METHODS[method_name]
            except KeyError:
                return self.error_response(
                    message_id, f"Method not found: {method_name}"
                )
        except Exception as request_error:
            return self.error_response(0, f"Failed to process request: {request_error}")

        try:
            return [1, message_id, None, handler(method_params)]
        except Exception as method_error:
            return self.error_response(message_id, f"Internal error: {method_error}")

    def error_response(self, msg_id: Any, error: str) -> list[Any]:
        """Build a MessagePack-RPC error response."""
        return [1, msg_id, error, None]


def main() -> None:
    """Serve the socket path supplied on the command line."""
    if len(sys.argv) < 2:
        print("Usage: python msgpack_server.py <socket_path>")
        sys.exit(1)

    msgpack_server: Final = MessagePackRPCServer(sys.argv[1])
    try:
        msgpack_server.start()
    except KeyboardInterrupt:
        print("\nShutting down MessagePack-RPC server...")
        msgpack_server.stop()


if __name__ == "__main__":
    main()
