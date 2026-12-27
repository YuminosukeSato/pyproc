"""Check read-only worker configuration and per-request mutable state."""

from __future__ import annotations

import threading
from typing import Final

import pytest

from pyproc_worker._final import FinalFields
from pyproc_worker.cancellation import (
    CancellableOperation,
    CancellationError,
    CancellationManager,
    make_cancellable,
)
from pyproc_worker.codec import HAS_MSGSPEC, MsgpackCodec, MsgspecCodec
from pyproc_worker.tracing import WorkerTracing, get_tracing


def _assert_read_only(target: object, *names: str) -> None:
    """Attempt replacement and deletion dynamically, bypassing static checks."""
    for name in names:
        with pytest.raises(AttributeError):
            setattr(target, name, None)
        with pytest.raises(AttributeError):
            delattr(target, name)


class TestRuntimeState:
    @pytest.mark.skipif(not HAS_MSGSPEC, reason="msgspec not installed")
    @pytest.mark.parametrize("codec_type", [MsgspecCodec, MsgpackCodec])
    def test_codec_reuses_fixed_encoder_and_decoder(
        self,
        codec_type: type[MsgspecCodec | MsgpackCodec],
    ) -> None:
        """Both encodings retain their original encoder and decoder across calls."""
        codec: Final = codec_type()
        encoder: Final = codec.encoder
        decoder: Final = codec.decoder
        _assert_read_only(
            codec,
            "name",
            "encoder",
            "decoder",
            "_MsgspecCodec__encoder",
            "_MsgspecCodec__decoder",
        )
        assert codec.decode(codec.encode({"answer": 42})) == {"answer": 42}
        assert codec.encoder is encoder
        assert codec.decoder is decoder

    def test_tracing_uses_initial_settings(self, monkeypatch: pytest.MonkeyPatch) -> None:
        """A worker keeps the settings it read when it was constructed."""
        monkeypatch.setenv("PYPROC_TRACING_ENABLED", "false")
        monkeypatch.setenv("PYPROC_SERVICE_NAME", "original")
        tracing: Final = WorkerTracing(worker_id="test-worker")
        monkeypatch.setenv("PYPROC_SERVICE_NAME", "changed")
        _assert_read_only(tracing, "worker_id", "manager")
        _assert_read_only(tracing.manager, "enabled", "service_name", "tracer")
        assert tracing.manager.service_name == "original"
        assert tracing.manager.tracer is None
        with tracing.trace_request({}) as span:
            assert span is None

    def test_worker_tracing_is_reused(self) -> None:
        """Calls in a process reuse the lazily created worker tracer."""
        assert get_tracing() is get_tracing()

    def test_request_state_is_released_after_cancellation(self) -> None:
        """Cancellation signals only the active request, and cleanup runs once."""
        manager: Final = CancellationManager()
        cleaned: Final[list[int]] = []

        def cancel_first_request() -> None:
            with manager.track_request(1) as event:
                manager.add_cleanup_callback(1, lambda: cleaned.append(1))
                assert manager.cancel_request(1)
                assert event.is_set()
                assert not manager.cancel_request(1)

        with manager.track_request(2) as other:
            with pytest.raises(CancellationError, match="during execution") as caught:
                cancel_first_request()
            assert not other.is_set()
            assert isinstance(caught.value, CancellationError)
            assert caught.value.request_id == 1
            _assert_read_only(caught.value, "request_id", "reason")
        assert not manager.is_cancelled(1)
        assert not manager.cancel_request(1)
        with manager.track_request(1) as replacement:
            assert not replacement.is_set()
        assert cleaned == [1]

    def test_cancellation_propagates_through_context(self) -> None:
        """Exception metadata stays read-only while Python attaches the traceback."""
        manager: Final = CancellationManager()

        def check_active_request() -> None:
            with manager.track_request(7):
                assert manager.cancel_request(7)
                manager.check_cancellation(7)

        with pytest.raises(CancellationError, match="Operation cancelled") as caught:
            check_active_request()
        assert isinstance(caught.value, CancellationError)
        assert caught.value.reason == "Operation cancelled"
        assert caught.value.__traceback__ is not None
        manager.check_cancellation(7)

    def test_only_final_fields_are_protected(self) -> None:
        """Inherited settings are fixed, while a regular field remains writable."""

        class Settings(FinalFields):
            name: Final[str]

            def __init__(self) -> None:
                self.name = "worker"

        class State(Settings):
            count: int = 0

        state: Final = State()
        state.count += 1
        _assert_read_only(state, "name")
        assert state.name == "worker"
        assert state.count == 1
        del state.count
        assert state.count == 0

    def test_fixed_settings_and_mutable_progress(self) -> None:
        """A second assignment inside the worker cannot change either fixed setting."""
        event: Final = threading.Event()
        interval: Final = 2
        operation: Final = CancellableOperation(event, check_interval=interval)
        operation.check()
        _assert_read_only(
            operation,
            "_CancellableOperation__cancel_event",
            "_CancellableOperation__check_interval",
            "_CancellableOperation__progress",
        )
        assert operation.cancel_event is event
        assert operation.check_interval == interval
        assert operation.iteration == 1
        operation.check()
        assert operation.iteration == interval

    def test_operation_check_interval(self) -> None:
        """The operation alone advances its counter and checks on schedule."""
        event: Final = threading.Event()
        interval: Final = 2
        operation: Final = CancellableOperation(event, check_interval=interval)
        _assert_read_only(operation, "iteration", "check_interval", "cancel_event")
        assert operation.cancel_event is event
        assert operation.check_interval == interval
        event.set()
        operation.check()
        assert operation.iteration == 1
        with pytest.raises(CancellationError, match="Operation cancelled"):
            operation.check()
        assert operation.iteration == interval
        with pytest.raises(CancellationError, match="at exit"), operation:
            pass
        with pytest.raises(ValueError, match="original"), operation:
            raise ValueError("original")

    def test_cancellable_wrapper_forwards_supported_arguments(self) -> None:
        """Both legacy signatures retain their cancellation behavior."""
        event: Final = threading.Event()

        @make_cancellable
        def accepts_event(
            _request: dict[str, int],
            cancel_event: threading.Event,
        ) -> threading.Event:
            return cancel_event

        @make_cancellable
        def regular(request: dict[str, int]) -> int:
            return request["id"]

        assert accepts_event({}, event) is event
        assert regular({"id": 1}, event) == 1
