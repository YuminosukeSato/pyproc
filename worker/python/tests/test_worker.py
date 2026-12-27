"""Runtime invariants of workers, exposed endpoints and client connections."""

from __future__ import annotations

import socket
from typing import TYPE_CHECKING, Final
from unittest.mock import patch

import pytest

import pyproc_worker
from pyproc_worker import FramedConnection, Worker
from pyproc_worker._transport import UnixListener
from pyproc_worker.codec import JSONCodec

if TYPE_CHECKING:
    from collections.abc import Iterator


@pytest.fixture
def streams() -> Iterator[tuple[FramedConnection, FramedConnection]]:
    """Run deterministic frame checks over a local pair, with no listening socket."""
    pair: Final = socket.socketpair()
    left: Final = pair[0]
    right: Final = pair[1]
    with left, right:
        left.settimeout(3)
        right.settimeout(3)
        yield FramedConnection(left, JSONCodec()), FramedConnection(right, JSONCodec())


class TestWorkerState:
    @pytest.mark.parametrize(
        "attribute",
        ["socket_path", "codec", "tracing", "cancellation_manager", "conn", "framed_conn"],
    )
    def test_worker_settings_cannot_be_replaced(self, attribute: str) -> None:
        worker: Final = Worker("unused", "json")
        with pytest.raises(AttributeError):
            setattr(worker, attribute, None)

    @pytest.mark.parametrize("attribute", ["conn", "codec", "max_frame_size"])
    def test_channel_settings_cannot_be_replaced(
        self,
        attribute: str,
        streams: tuple[FramedConnection, FramedConnection],
    ) -> None:
        with pytest.raises(AttributeError):
            setattr(streams[0], attribute, None)

    def test_endpoint_view_is_read_only(self) -> None:
        methods: Final = vars(pyproc_worker)["_exposed_functions"]
        with pytest.raises(TypeError):
            methods["health"] = methods["health"]

    def test_repeated_connections_and_wrapped_messages(
        self,
        streams: tuple[FramedConnection, FramedConnection],
    ) -> None:
        worker: Final = Worker("unused", "json")
        client: Final = streams[0]
        channel: Final = streams[1]
        client.write_message(b'{"type":"cancellation","payload":{"id":3}}')
        client.write_message(b'{"type":"unsupported"}')
        client.write_message(b'{"type":"request","payload":{"id":5,"method":"health"}}')
        client.write_message(b'{"id":6,"method":"missing"}')
        client.conn.shutdown(socket.SHUT_WR)
        worker.handle_connection(channel)
        wrapped: Final = client.codec.decode(client.read_message() or b"")
        assert wrapped["id"] == 5  # noqa: PLR2004
        assert wrapped["ok"]
        assert wrapped["body"]["status"] == "healthy"
        assert client.codec.decode(client.read_message() or b"") == {
            "id": 6,
            "ok": False,
            "error": "Method 'missing' not found",
        }

    def test_failed_frame_does_not_affect_the_next_client(
        self,
        streams: tuple[FramedConnection, FramedConnection],
    ) -> None:
        """Only the failing client's channel closes. The worker configuration stays fixed."""
        worker: Final = Worker("unused", "json")
        original_codec: Final = worker.codec
        first: Final = streams[0]
        first.write_message(b"")
        first.conn.shutdown(socket.SHUT_WR)
        pair: Final = socket.socketpair()
        with pair[0], pair[1], patch.object(UnixListener, "bind") as bind:
            for stream in pair:
                stream.settimeout(3)
            second: Final = FramedConnection(pair[0], original_codec)
            request: Final = {"id": 2, "method": "health"}
            second.write_message(original_codec.encode(request))
            second.conn.shutdown(socket.SHUT_WR)
            listener: Final = bind.return_value.__enter__.return_value
            listener.accept.side_effect = [(streams[1].conn, ""), (pair[1], ""), KeyboardInterrupt]
            worker.start()

            error: Final = original_codec.decode(first.read_message() or b"")
            assert error["ok"] is False
            assert first.read_message() is None
            reply: Final = original_codec.decode(second.read_message() or b"")
            assert reply["id"] == request["id"]
            assert reply["body"]["status"] == "healthy"
            assert second.read_message() is None
            assert worker.codec is original_codec
