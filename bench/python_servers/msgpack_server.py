#!/usr/bin/env python3
"""
MessagePack-RPC server implementation over Unix Domain Socket.
"""

import os
import socket
import struct
import sys
import threading
import msgpack
from base_server import METHODS


class MessagePackRPCServer:
    """MessagePack-RPC server using Unix Domain Socket."""

    def __init__(self, socket_path):
        self.socket_path = socket_path
        self.sock = None
        self.running = False

    def start(self):
        """Start the MessagePack-RPC server."""
        # Remove existing socket file if it exists
        if os.path.exists(self.socket_path):
            os.unlink(self.socket_path)

        # Create Unix Domain Socket
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.bind(self.socket_path)
        self.sock.listen(5)
        self.running = True

        print(f"MessagePack-RPC server listening on {self.socket_path}")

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
                # Read length prefix (4 bytes)
                length_prefix = self.recv_exact(conn, 4)
                if not length_prefix:
                    break

                # Unpack message length
                frame_size = struct.unpack(">I", length_prefix)[0]

                # Read message data
                encoded_request = self.recv_exact(conn, frame_size)
                if not encoded_request:
                    break

                # Process request
                response = self.process_request(encoded_request)

                # Send response
                self.send_message(conn, response)
        except Exception as connection_error:
            print(f"Error handling connection: {connection_error}")
        finally:
            conn.close()

    def recv_exact(self, conn, n):
        """Receive exactly n bytes from connection."""
        received_bytes = b""
        while len(received_bytes) < n:
            chunk = conn.recv(n - len(received_bytes))
            if not chunk:
                return None
            received_bytes += chunk
        return received_bytes

    def send_message(self, conn, message):
        """Send a MessagePack message with length prefix."""
        # Pack the message
        encoded_message = msgpack.packb(message)

        # Send length prefix
        length_prefix = struct.pack(">I", len(encoded_message))
        conn.sendall(length_prefix)

        # Send message data
        conn.sendall(encoded_message)

    def process_request(self, data):
        """Process a MessagePack-RPC request and return a response."""
        try:
            # Unpack the request
            request = msgpack.unpackb(data, raw=False)

            # Validate request format [type, msgid, method, params]
            if not isinstance(request, list) or len(request) != 4:
                return self.error_response(0, "Invalid request format")

            message_type, message_id, method_name, method_params = request

            # Check message type (0 = request)
            if message_type != 0:
                return self.error_response(message_id, "Invalid message type")

            # Check if method exists
            if method_name not in METHODS:
                return self.error_response(message_id, f"Method not found: {method_name}")

            try:
                # Call the method
                method_result = METHODS[method_name](method_params)

                # Return success response [type, msgid, error, result]
                return [1, message_id, None, method_result]
            except Exception as method_error:
                # Return error response
                return self.error_response(message_id, f"Internal error: {str(method_error)}")
        except Exception as request_error:
            return self.error_response(0, f"Failed to process request: {str(request_error)}")

    def error_response(self, msg_id, error):
        """Create an error response."""
        # Response format: [type, msgid, error, result]
        return [1, msg_id, error, None]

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
        print("Usage: python msgpack_server.py <socket_path>")
        sys.exit(1)

    socket_path = sys.argv[1]
    msgpack_server = MessagePackRPCServer(socket_path)

    try:
        msgpack_server.start()
    except KeyboardInterrupt:
        print("\nShutting down MessagePack-RPC server...")
        msgpack_server.stop()


if __name__ == "__main__":
    main()
