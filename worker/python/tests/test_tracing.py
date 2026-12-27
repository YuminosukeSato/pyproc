"""Test OpenTelemetry tracing support."""

import os
from typing import Final

import pytest

from pyproc_worker.tracing import (
    HAS_OTEL,
    TracingManager,
    WorkerTracing,
    extract_trace_context,
    trace_method,
)


class TestWorkerTracing:
    def test_tracing_disabled_without_otel(self) -> None:
        """Test that tracing is disabled when OpenTelemetry is not installed."""
        tracing_manager: Final = TracingManager(enabled=not HAS_OTEL)
        assert not tracing_manager.enabled

    def test_tracing_manager_init(self) -> None:
        """Test TracingManager initialization."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        tracing_manager: Final = TracingManager(enabled=True, service_name="test-service")
        assert tracing_manager.enabled
        assert tracing_manager.service_name == "test-service"

    def test_worker_tracing_init(self) -> None:
        """Test WorkerTracing initialization."""
        worker_tracing: Final = WorkerTracing(worker_id="test-worker")
        assert worker_tracing.worker_id == "test-worker"
        assert worker_tracing.manager is not None

    def test_trace_request_context(self) -> None:
        """Test creating trace context for a request."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        worker_tracing: Final = WorkerTracing(worker_id="test-worker")
        request: Final = {
            "id": 123,
            "method": "test_method",
            "body": {"data": "test"},
        }

        with worker_tracing.trace_request(request) as request_span:
            # Span should be None if tracing is disabled by default
            if os.environ.get("PYPROC_TRACING_ENABLED") != "true":
                assert request_span is None
            else:
                assert request_span is not None

    def test_trace_method_decorator(self) -> None:
        """Test the trace_method decorator."""

        @trace_method
        def double_value(request_body):
            return {"result": request_body.get("value", 0) * 2}

        request_body: Final = {"value": 21}
        response_body: Final = double_value(request_body)
        assert response_body == {"result": 42}
        assert double_value.__name__ == "double_value"

    def test_add_response_headers(self) -> None:
        """Test adding trace headers to response."""
        worker_tracing: Final = WorkerTracing()
        response: Final = {"id": 1, "ok": True, "body": {}}

        worker_tracing.add_response_headers(response)

        # Headers should only be added if tracing is enabled
        if os.environ.get("PYPROC_TRACING_ENABLED") == "true" and HAS_OTEL:
            assert "headers" in response
        else:
            # Headers might be added but empty if tracing is disabled
            assert "headers" not in response or response["headers"] == {}

    def test_tracing_with_exception(self) -> None:
        """Test tracing behavior when an exception occurs."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        os.environ["PYPROC_TRACING_ENABLED"] = "true"
        worker_tracing: Final = WorkerTracing()

        request: Final = {"id": 1, "method": "failing_method"}

        try:
            with worker_tracing.trace_request(request) as request_span:
                error_message: Final = "Test error"
                raise ValueError(error_message)
        except ValueError:
            pass  # Expected

        # Clean up
        del os.environ["PYPROC_TRACING_ENABLED"]


class TestTraceContext:
    def test_extract_inject_context(self) -> None:
        """Test context extraction and injection."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        tracing_manager: Final = TracingManager(enabled=True)

        # Test injection
        trace_headers: Final = {}
        tracing_manager.inject_context(trace_headers)

        # Test extraction (should not fail even with empty carrier)
        trace_context: Final = tracing_manager.extract_context(trace_headers)
        # Context could be None or an empty context
        assert trace_context is not None or not tracing_manager.enabled

    def test_extract_trace_context_valid(self) -> None:
        """Test extract_trace_context with valid traceparent."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        trace_headers: Final = {
            "traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
            "tracestate": "congo=t61rcWkgMzE",
        }
        trace_context: Final = extract_trace_context(trace_headers)
        assert trace_context is not None

    def test_extract_trace_context_missing_traceparent(self) -> None:
        """Test extract_trace_context with missing traceparent."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        # Should not crash when traceparent is missing
        trace_headers: Final = {}
        trace_context: Final = extract_trace_context(trace_headers)
        # Function should handle gracefully (return context with empty values)
        assert trace_context is not None

    def test_extract_trace_context_partial(self) -> None:
        """Test extract_trace_context with only traceparent (no tracestate)."""
        if not HAS_OTEL:
            pytest.skip("OpenTelemetry not installed")

        trace_headers: Final = {
            "traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
        }
        trace_context: Final = extract_trace_context(trace_headers)
        assert trace_context is not None

    def test_extract_trace_context_without_otel(self) -> None:
        """Test extract_trace_context when OpenTelemetry is not available."""
        if HAS_OTEL:
            pytest.skip("OpenTelemetry is installed, skipping negative test")

        trace_headers: Final = {
            "traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
        }
        trace_context: Final = extract_trace_context(trace_headers)
        assert trace_context is None
