#!/usr/bin/env python3
"""XML-RPC benchmark server over a Unix domain socket."""

from __future__ import annotations

import sys
from pathlib import Path
from socketserver import UnixStreamServer
from typing import Final
from xmlrpc.server import (
    SimpleXMLRPCDispatcher,
    SimpleXMLRPCRequestHandler,
    SimpleXMLRPCServer,
)

from base_server import METHODS


class _UnixRequestHandler(SimpleXMLRPCRequestHandler):
    """Avoid setting the TCP-only TCP_NODELAY option on a Unix socket."""

    disable_nagle_algorithm: Final = False


class UnixXMLRPCServer(UnixStreamServer, SimpleXMLRPCServer):
    """Dispatch XML-RPC calls through one Unix listener."""

    def __init__(
        self,
        socket_path: str,
        requestHandler: type[SimpleXMLRPCRequestHandler] | None = None,
        logRequests: bool = False,
    ) -> None:
        """Bind the Unix listener and register the shared workloads."""
        self.__socket_path: Final = socket_path
        path: Final = Path(socket_path)
        if path.is_socket():
            path.unlink()

        self.__log_requests: Final = logRequests
        # SimpleXMLRPCServer.__init__ would also construct a TCP server.
        SimpleXMLRPCDispatcher.__init__(self, allow_none=True, use_builtin_types=True)
        UnixStreamServer.__init__(
            self, socket_path, requestHandler or _UnixRequestHandler
        )
        for method_name, handler in METHODS.items():
            self.register_function(handler, method_name)

        print(f"XML-RPC server listening on {socket_path}")

    @property
    def logRequests(self) -> bool:
        """Keep the request handler's standard logging flag read-only."""
        return self.__log_requests

    @property
    def socket_path(self) -> str:
        """Return the configured Unix socket path."""
        return self.__socket_path

    def server_bind(self) -> None:
        """Set the socket permissions before accepting clients."""
        super().server_bind()
        Path(self.socket_path).chmod(0o660)

    def shutdown(self) -> None:
        """Stop serving and remove the socket file."""
        super().shutdown()
        path: Final = Path(self.socket_path)
        if path.is_socket():
            path.unlink(missing_ok=True)


def main() -> None:
    """Serve the socket path supplied on the command line."""
    if len(sys.argv) < 2:
        print("Usage: python xmlrpc_server.py <socket_path>")
        sys.exit(1)

    with UnixXMLRPCServer(sys.argv[1]) as xmlrpc_server:
        try:
            print(f"XML-RPC server running on {xmlrpc_server.socket_path}")
            xmlrpc_server.serve_forever()
        except KeyboardInterrupt:
            print("\nShutting down XML-RPC server...")
            xmlrpc_server.shutdown()


if __name__ == "__main__":
    main()
