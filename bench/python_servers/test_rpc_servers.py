"""Regression tests for the shared benchmark server lifecycle and wire formats."""

from __future__ import annotations

import io
import json
import socket
import tempfile
import unittest
from typing import Final
from unittest.mock import MagicMock, patch
from xmlrpc.client import dumps, loads

from base_server import METHODS
from jsonrpc_server import JSONRPCServer
from xmlrpc_server import UnixXMLRPCServer


class TestRPCServers(unittest.TestCase):
    """Exercise server behavior without a live socket or external processes."""

    def test_private_state(self) -> None:
        """Reject replacing the listener, its configuration or a handler."""
        server: Final = JSONRPCServer("benchmark.sock")
        for field in ("socket_path", "sock", "running"):
            with self.subTest(field=field), self.assertRaises(AttributeError):
                setattr(server, field, None)
        self.assertFalse(hasattr(METHODS, "__setitem__"))

    def test_connection(self) -> None:
        """Read two requests on the same connection, including a split character."""
        server: Final = JSONRPCServer("benchmark.sock")
        client: Final = MagicMock(spec=socket.socket)
        client.recv.side_effect = [
            b'{"jsonrpc":"2.0","method":"echo_test","params":"\xe6',
            b'\x97\xa5","id":1}\n',
            b'{"jsonrpc":"2.0","method":"missing","id":2}\n',
            b"",
        ]
        server.handle_connection(client)
        replies: Final = [
            json.loads(call.args[0]) for call in client.sendall.call_args_list
        ]
        self.assertEqual(replies[0]["result"]["echo"], "日")
        self.assertEqual(replies[1]["id"], 2)
        self.assertEqual(replies[1]["error"]["code"], -32601)
        client.close.assert_called_once()

    def test_interrupt(self) -> None:
        """Release the listener even when accept is interrupted."""
        with tempfile.TemporaryDirectory() as root, patch("socket.socket") as factory:
            server: Final = JSONRPCServer(f"{root}/benchmark.sock")
            listener: Final = factory.return_value.__enter__.return_value
            listener.accept.side_effect = KeyboardInterrupt
            with patch("pathlib.Path.chmod") as chmod:
                with self.assertRaises(KeyboardInterrupt):
                    server.start()
            chmod.assert_called_once_with(0o660)
            listener.close.assert_called_once()
            self.assertFalse(server.running)
            self.assertIsNone(server.sock)

    def test_xml_dispatch(self) -> None:
        """Use the real XML-RPC request handler with an in-memory HTTP POST."""
        payload: Final = dumps(({"value": 42},), methodname="predict").encode()
        headers: Final = (
            f"POST /RPC2 HTTP/1.0\r\nContent-Type: text/xml\r\nContent-Length: {len(payload)}\r\n\r\n"
        ).encode()
        client: Final = MagicMock(spec=socket.socket)
        output: Final = MagicMock()
        client.makefile.side_effect = [io.BytesIO(headers + payload), output]
        with tempfile.TemporaryDirectory() as root, patch("socket.socket") as factory:
            endpoint: Final = f"{root}/xml.sock"
            with patch("pathlib.Path.chmod"), UnixXMLRPCServer(endpoint) as server:
                factory.assert_called_once_with(socket.AF_UNIX, socket.SOCK_STREAM)
                factory.return_value.bind.assert_called_once_with(endpoint)
                for attribute in ("socket_path", "logRequests"):
                    with (
                        self.subTest(attribute=attribute),
                        self.assertRaises(AttributeError),
                    ):
                        setattr(server, attribute, None)
                server.finish_request(client, "")
        client.setsockopt.assert_not_called()
        wire: Final = b"".join(call.args[0] for call in output.write.call_args_list)
        response: Final = loads(wire.split(b"\r\n\r\n", 1)[1])[0][0]
        self.assertEqual(response["result"], 84)
