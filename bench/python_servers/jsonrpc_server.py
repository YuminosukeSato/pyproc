#!/usr/bin/env python3
"""
JSON-RPC 2.0 server implementation over Unix Domain Socket.
"""

import json
import os
import socket
import sys
import threading
from base_server import METHODS


class JSONRPCServer:
    """JSON-RPC 2.0 server using Unix Domain Socket."""

    def __init__(self, socket_path):
        self.socket_path = socket_path
        self.sock = None
        self.running = False

    def start(self):
        """Start the JSON-RPC server."""
        # Remove existing socket file if it exists
        if os.path.exists(self.socket_path):
            os.unlink(self.socket_path)

        # Create Unix Domain Socket
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.bind(self.socket_path)
        self.sock.listen(5)
        self.running = True

        print(f"JSON-RPC server listening on {self.socket_path}")

        while self.running:
            try:
                client_socket, _ = self.sock.accept()
                # Handle each connection in a separate thread
                client_thread = threading.Thread(
                    target=self.handle_connection,
                    args=(client_socket,),
                )
                client_thread.daemon = True
                client_thread.start()
            except Exception as accept_error:
                if self.running:
                    print(f"Error accepting connection: {accept_error}")

    def handle_connection(self, conn):
        """Handle a client connection."""
        try:
            while True:
                # Read JSON-RPC request
                request = self.read_message(conn)
                if not request:
                    break

                # Process request
                response = self.process_request(request)

                # Send response
                self.send_message(conn, response)
        except Exception as connection_error:
            print(f"Error handling connection: {connection_error}")
        finally:
            conn.close()

    def read_message(self, conn):
        """Read a JSON message from the connection."""
        # Read until we get a complete JSON object
        received_bytes = b""
        decoder = json.JSONDecoder()

        while True:
            chunk = conn.recv(4096)
            if not chunk:
                return None

            received_bytes += chunk
            try:
                # Try to decode JSON from buffer
                json_text = received_bytes.decode("utf-8")
                request, request_end = decoder.raw_decode(json_text)
                # Remove processed data from buffer
                received_bytes = json_text[request_end:].encode("utf-8")
                return request
            except (json.JSONDecodeError, UnicodeDecodeError):
                # Need more data
                continue

    def send_message(self, conn, message):
        """Send a JSON message to the connection."""
        encoded_message = json.dumps(message).encode("utf-8")
        conn.sendall(encoded_message)

    def process_request(self, request):
        """Process a JSON-RPC request and return a response."""
        # Validate request format
        if not isinstance(request, dict):
            return self.error_response(None, -32700, "Parse error")

        protocol_version = request.get("jsonrpc")
        method_name = request.get("method")
        method_params = request.get("params")
        request_id = request.get("id")

        # Validate JSON-RPC version
        if protocol_version != "2.0":
            return self.error_response(request_id, -32600, "Invalid Request")

        # Check if method exists
        if method_name not in METHODS:
            return self.error_response(request_id, -32601, "Method not found")

        try:
            # Call the method
            method_result = METHODS[method_name](method_params)

            # Return success response
            return {"jsonrpc": "2.0", "result": method_result, "id": request_id}
        except Exception as method_error:
            # Return error response
            return self.error_response(request_id, -32603, f"Internal error: {str(method_error)}")

    def error_response(self, req_id, code, message):
        """Create an error response."""
        return {
            "jsonrpc": "2.0",
            "error": {"code": code, "message": message},
            "id": req_id,
        }

    def stop(self):
        """Stop the server."""
        self.running = False
        if self.sock:
            self.sock.close()
        if os.path.exists(self.socket_path):
            os.unlink(self.socket_path)


def main():
    """Main entry point."""
    if len(sys.argv) < 2:
        print("Usage: python jsonrpc_server.py <socket_path>")
        sys.exit(1)

    socket_path = sys.argv[1]
    jsonrpc_server = JSONRPCServer(socket_path)

    try:
        jsonrpc_server.start()
    except KeyboardInterrupt:
        print("\nShutting down JSON-RPC server...")
        jsonrpc_server.stop()


if __name__ == "__main__":
    main()
