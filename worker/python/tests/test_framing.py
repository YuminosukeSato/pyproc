from __future__ import annotations

import os
import socket
import stat
import struct
import threading
from typing import TYPE_CHECKING, Final

import pytest

import pyproc_worker
from pyproc_worker import FramedConnection, Worker, _bind_socket
from pyproc_worker._endpoints import ENDPOINTS
from pyproc_worker.codec import JSONCodec

if TYPE_CHECKING:
    from collections.abc import Iterator
    from pathlib import Path


@pytest.fixture
def socket_pair() -> Iterator[tuple[socket.socket, socket.socket]]:
    pair: Final = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
    with pair[0], pair[1]:
        for stream in pair:
            stream.settimeout(5)
        yield pair


def _make_json_connection(
    stream_socket: socket.socket,
    max_payload_bytes: int = 1024,
) -> FramedConnection:
    return FramedConnection(stream_socket, JSONCodec(), max_frame_size=max_payload_bytes)


class TestFramedConnection:
    def test_limit_matches_go_default(self) -> None:
        assert pyproc_worker.MAX_FRAME_SIZE == 10 * 1024 * 1024

    def test_round_trip_larger_than_one_chunk(
        self,
        socket_pair: tuple[socket.socket, socket.socket],
    ) -> None:
        sender_socket: Final = socket_pair[0]
        receiver_socket: Final = socket_pair[1]
        payload: Final = os.urandom(600 * 1024)
        sender_thread: Final = threading.Thread(
            target=_make_json_connection(sender_socket, len(payload)).write_message,
            args=(payload,),
        )
        sender_thread.start()
        assert _make_json_connection(receiver_socket, len(payload)).read_message() == payload
        sender_thread.join()

    def test_oversized_length_is_rejected_before_reading(
        self,
        socket_pair: tuple[socket.socket, socket.socket],
    ) -> None:
        sender_socket: Final = socket_pair[0]
        receiver_socket: Final = socket_pair[1]
        sender_socket.sendall(b"\xff\xff\xff\xff")
        with pytest.raises(ValueError, match="exceeds max frame size"):
            _make_json_connection(receiver_socket).read_message()

    @pytest.mark.parametrize("partial_frame", [b"\x00\x00", struct.pack(">I", 10) + b"abc"])
    def test_truncated_frame_is_an_error(
        self,
        socket_pair: tuple[socket.socket, socket.socket],
        partial_frame: bytes,
    ) -> None:
        sender_socket: Final = socket_pair[0]
        receiver_socket: Final = socket_pair[1]
        sender_socket.sendall(partial_frame)
        sender_socket.shutdown(socket.SHUT_WR)
        with pytest.raises(RuntimeError, match="Connection closed after"):
            _make_json_connection(receiver_socket).read_message()

    def test_clean_close_returns_none(
        self,
        socket_pair: tuple[socket.socket, socket.socket],
    ) -> None:
        sender_socket: Final = socket_pair[0]
        receiver_socket: Final = socket_pair[1]
        sender_socket.close()
        assert _make_json_connection(receiver_socket).read_message() is None

    def test_write_rejects_oversized_message(
        self,
        socket_pair: tuple[socket.socket, socket.socket],
    ) -> None:
        with pytest.raises(ValueError, match="exceeds max frame size"):
            _make_json_connection(socket_pair[0], max_payload_bytes=4).write_message(b"12345")

    def test_oversized_response_becomes_an_error(
        self,
        socket_pair: tuple[socket.socket, socket.socket],
    ) -> None:
        def big(_request_body: object) -> str:
            return "x" * 2048

        client_socket: Final = socket_pair[0]
        worker_socket: Final = socket_pair[1]
        worker: Final = Worker("unused", "json")
        client_connection: Final = _make_json_connection(client_socket)
        for _ in range(2):  # the connection stays usable
            client_connection.write_message(b'{"id": 7, "method": "big", "body": {}}')
        client_socket.shutdown(socket.SHUT_WR)
        with ENDPOINTS.isolated(big):
            worker.handle_connection(_make_json_connection(worker_socket))

        def check_error_response() -> None:
            """Read one error without consuming the next response."""
            error_response: Final = JSONCodec().decode(client_connection.read_message() or b"")
            assert error_response["id"] == 7  # noqa: PLR2004
            assert error_response["ok"] is False
            assert "exceeds max frame size" in error_response["error"]

        for _ in range(2):
            check_error_response()


class TestUnixListener:
    @pytest.mark.parametrize(
        ("umask", "expected_mode"),
        [(0o000, 0o660), (0o022, 0o640), (0o077, 0o600)],
    )
    def test_socket_never_grants_access_to_others(
        self,
        tmp_path: Path,
        umask: int,
        expected_mode: int,
    ) -> None:
        socket_path: Final = tmp_path / "w.sock"
        previous_umask: Final = os.umask(umask)
        try:
            listener: Final = _bind_socket(str(socket_path))
            assert os.umask(umask) == umask
        finally:
            os.umask(previous_umask)
        with listener:
            assert stat.S_IMODE(socket_path.stat().st_mode) == expected_mode

    def test_stale_socket_is_replaced(self, tmp_path: Path) -> None:
        socket_path: Final = str(tmp_path / "w.sock")
        _bind_socket(socket_path).close()
        _bind_socket(socket_path).close()

    def test_other_files_are_not_replaced(self, tmp_path: Path) -> None:
        regular_file: Final = tmp_path / "important.txt"
        regular_file.write_text("keep me")
        with pytest.raises(FileExistsError):
            _bind_socket(str(regular_file))
        assert regular_file.read_text() == "keep me"
