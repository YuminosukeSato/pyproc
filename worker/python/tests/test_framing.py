from __future__ import annotations

import os
import socket
import stat
import struct
import threading
from typing import TYPE_CHECKING

import pytest

import pyproc_worker
from pyproc_worker import FramedConnection, Worker, _bind_socket
from pyproc_worker.codec import JSONCodec

if TYPE_CHECKING:
    from collections.abc import Iterator
    from pathlib import Path


@pytest.fixture
def pair() -> Iterator[tuple[socket.socket, socket.socket]]:
    left, right = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
    left.settimeout(5)
    right.settimeout(5)
    yield left, right
    left.close()
    right.close()


def _framed(conn: socket.socket, limit: int = 1024) -> FramedConnection:
    return FramedConnection(conn, JSONCodec(), max_frame_size=limit)


def test_limit_matches_go_default() -> None:
    assert pyproc_worker.MAX_FRAME_SIZE == 10 * 1024 * 1024


def test_round_trip_larger_than_one_chunk(pair: tuple[socket.socket, socket.socket]) -> None:
    left, right = pair
    data = os.urandom(600 * 1024)
    sender = threading.Thread(target=_framed(left, len(data)).write_message, args=(data,))
    sender.start()
    assert _framed(right, len(data)).read_message() == data
    sender.join()


def test_oversized_length_is_rejected_before_reading(
    pair: tuple[socket.socket, socket.socket],
) -> None:
    left, right = pair
    left.sendall(b"\xff\xff\xff\xff")
    with pytest.raises(ValueError, match="exceeds max frame size"):
        _framed(right).read_message()


@pytest.mark.parametrize("sent", [b"\x00\x00", struct.pack(">I", 10) + b"abc"])
def test_truncated_frame_is_an_error(
    pair: tuple[socket.socket, socket.socket],
    sent: bytes,
) -> None:
    left, right = pair
    left.sendall(sent)
    left.shutdown(socket.SHUT_WR)
    with pytest.raises(RuntimeError, match="Connection closed after"):
        _framed(right).read_message()


def test_clean_close_returns_none(pair: tuple[socket.socket, socket.socket]) -> None:
    left, right = pair
    left.close()
    assert _framed(right).read_message() is None


def test_write_rejects_oversized_message(pair: tuple[socket.socket, socket.socket]) -> None:
    with pytest.raises(ValueError, match="exceeds max frame size"):
        _framed(pair[0], limit=4).write_message(b"12345")


def test_oversized_response_becomes_an_error(
    pair: tuple[socket.socket, socket.socket],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setitem(pyproc_worker._exposed_functions, "big", lambda _req: "x" * 2048)  # noqa: SLF001
    left, right = pair
    worker = Worker("unused", "json")
    worker.framed_conn = _framed(right)
    client = _framed(left)
    for _ in range(2):  # the connection stays usable
        client.write_message(b'{"id": 7, "method": "big", "body": {}}')
    left.shutdown(socket.SHUT_WR)
    worker._handle_connection()  # noqa: SLF001
    for _ in range(2):
        response = JSONCodec().decode(client.read_message() or b"")
        assert response["id"] == 7  # noqa: PLR2004
        assert response["ok"] is False
        assert "exceeds max frame size" in response["error"]


@pytest.mark.parametrize(("umask", "expected"), [(0o000, 0o660), (0o022, 0o640), (0o077, 0o600)])
def test_socket_never_grants_access_to_others(tmp_path: Path, umask: int, expected: int) -> None:
    path = tmp_path / "w.sock"
    old_umask = os.umask(umask)
    try:
        sock = _bind_socket(str(path))
        assert os.umask(umask) == umask
    finally:
        os.umask(old_umask)
    with sock:
        assert stat.S_IMODE(path.stat().st_mode) == expected


def test_stale_socket_is_replaced(tmp_path: Path) -> None:
    path = str(tmp_path / "w.sock")
    _bind_socket(path).close()
    _bind_socket(path).close()


def test_other_files_are_not_replaced(tmp_path: Path) -> None:
    path = tmp_path / "important.txt"
    path.write_text("keep me")
    with pytest.raises(FileExistsError):
        _bind_socket(str(path))
    assert path.read_text() == "keep me"
