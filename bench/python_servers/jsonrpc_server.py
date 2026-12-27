#!/usr/bin/env python3
"""JSON-RPC 2.0 benchmark server over a Unix domain socket."""

from __future__ import annotations

import json
import socket
import sys
from typing import Any, Final

from base_server import METHODS, Response, ThreadedRPCServer


class JSONRPCServer(ThreadedRPCServer[Any, Response]):
    """Handle JSON-RPC 2.0 messages."""

    __slots__ = ()

    @property
    def protocol(self) -> str:
        """Return the server's protocol name."""
        return "JSON-RPC"

    def read_message(self, conn: socket.socket) -> Any:
        """Read a JSON value, allowing UTF-8 characters to span reads."""
        received_bytes: Final = bytearray()
        decoder: Final = json.JSONDecoder()
        while chunk := conn.recv(4096):
            received_bytes.extend(chunk)
            try:
                return decoder.raw_decode(received_bytes.decode("utf-8"))[0]
            except (json.JSONDecodeError, UnicodeDecodeError):
                continue
        return None

    def send_message(self, conn: socket.socket, message: Response) -> None:
        """Send a UTF-8 JSON response."""
        conn.sendall(json.dumps(message).encode("utf-8"))

    def process_request(self, request: Any) -> Response:
        """Dispatch a JSON-RPC request, preserving the caller's ID."""
        if not isinstance(request, dict):
            return self.error_response(None, -32700, "Parse error")

        request_id: Final = request.get("id")
        if request.get("jsonrpc") != "2.0":
            return self.error_response(request_id, -32600, "Invalid Request")

        method_name: Final = request.get("method")
        try:
            handler: Final = METHODS[method_name]
        except (KeyError, TypeError):
            return self.error_response(request_id, -32601, "Method not found")

        try:
            method_result: Final = handler(request.get("params"))
            return {"jsonrpc": "2.0", "result": method_result, "id": request_id}
        except Exception as method_error:
            return self.error_response(
                request_id, -32603, f"Internal error: {method_error}"
            )

    def error_response(self, req_id: Any, code: int, message: str) -> Response:
        """Build a JSON-RPC error response."""
        return {
            "jsonrpc": "2.0",
            "error": {"code": code, "message": message},
            "id": req_id,
        }


def main() -> None:
    """Serve the socket path supplied on the command line."""
    if len(sys.argv) < 2:
        print("Usage: python jsonrpc_server.py <socket_path>")
        sys.exit(1)

    jsonrpc_server: Final = JSONRPCServer(sys.argv[1])
    try:
        jsonrpc_server.start()
    except KeyboardInterrupt:
        print("\nShutting down JSON-RPC server...")
        jsonrpc_server.stop()


if __name__ == "__main__":
    main()
