"""OpenTelemetry tracing support for pyproc worker."""

from __future__ import annotations

import logging
import os
from contextlib import contextmanager
from functools import cache
from importlib.metadata import PackageNotFoundError, version
from typing import TYPE_CHECKING, Any, Final, Protocol, TypeVar

from ._final import FinalFields

if TYPE_CHECKING:
    from collections.abc import Iterator
    from contextlib import AbstractContextManager

    from opentelemetry.context import Context

logger: Final = logging.getLogger(__name__)
_Result_co = TypeVar("_Result_co", covariant=True)

try:
    from opentelemetry import trace
    from opentelemetry.propagate import extract, inject
    from opentelemetry.sdk.resources import Resource
    from opentelemetry.sdk.trace import TracerProvider
    from opentelemetry.sdk.trace.export import BatchSpanProcessor, ConsoleSpanExporter
    from opentelemetry.trace import Status, StatusCode
except ImportError:
    HAS_OTEL: Final = False
    logger.debug("OpenTelemetry not installed, tracing disabled")
else:
    HAS_OTEL: Final = True


def _worker_package_version() -> str:
    """Return the installed worker version, or "unknown" in a plain source tree."""
    try:
        return version("pyproc-worker")
    except PackageNotFoundError:
        return "unknown"


class TracingManager(FinalFields):
    """Manage one tracer and its service configuration."""

    __slots__ = ("__enabled", "__service_name", "__tracer")

    __enabled: Final[bool]
    __service_name: Final[str]
    __tracer: Final[trace.Tracer | None]

    def __init__(self, enabled: bool = True, service_name: str = "pyproc-worker") -> None:
        """Initialize the tracing manager.

        Args:
            enabled: Whether tracing is requested.
            service_name: Name of the service for tracing.

        """
        self.__enabled = enabled and HAS_OTEL
        self.__service_name = service_name
        self.__tracer = self.__configure_tracer() if self.__enabled else None

    @property
    def enabled(self) -> bool:
        """Return whether tracing was requested and OpenTelemetry is installed."""
        return self.__enabled

    @property
    def service_name(self) -> str:
        """Return the service name assigned at startup."""
        return self.__service_name

    @property
    def tracer(self) -> trace.Tracer | None:
        """Return the configured tracer, or None when tracing is disabled."""
        return self.__tracer

    def __configure_tracer(self) -> trace.Tracer:
        """Set up the OpenTelemetry provider and return the worker tracer."""
        resource: Final = Resource.create(
            {
                "service.name": self.__service_name,
                "service.version": _worker_package_version(),
                "process.pid": os.getpid(),
            },
        )
        tracer_provider: Final = TracerProvider(resource=resource)
        if os.environ.get("PYPROC_TRACE_CONSOLE") == "true":
            console_processor: Final = BatchSpanProcessor(ConsoleSpanExporter())
            tracer_provider.add_span_processor(console_processor)

        trace.set_tracer_provider(tracer_provider)
        tracer: Final = trace.get_tracer(__name__)
        logger.info("OpenTelemetry tracing initialized for %s", self.__service_name)
        return tracer

    @staticmethod
    def __parent_context(context: dict[str, Any] | None) -> Context | None:
        """Extract only W3C trace headers when a parent is available."""
        if not context or "traceparent" not in context:
            return None
        trace_headers: Final = {"traceparent": context["traceparent"]}
        if "tracestate" in context:
            trace_headers["tracestate"] = context["tracestate"]
        return extract(trace_headers)

    @contextmanager
    def span(
        self,
        name: str,
        attributes: dict[str, Any] | None = None,
        context: dict[str, Any] | None = None,
    ) -> Iterator[trace.Span | None]:
        """Create a tracing span.

        Args:
            name: Name of the span.
            attributes: Span attributes.
            context: Context to extract the trace parent from.

        Yields:
            The span object or None if tracing is disabled.

        """
        if self.__tracer is None:
            yield None
            return

        with self.__tracer.start_as_current_span(
            name,
            context=self.__parent_context(context),
            attributes=attributes,
        ) as span:
            try:
                yield span
            except Exception as operation_error:
                if span:
                    span.set_status(Status(StatusCode.ERROR, str(operation_error)))
                    span.record_exception(operation_error)
                raise

    def inject_context(self, carrier: dict[str, Any]) -> None:
        """Inject the current trace context into a carrier when enabled."""
        if self.__enabled:
            inject(carrier)

    def extract_context(self, carrier: dict[str, Any]) -> Context | None:
        """Extract trace context from a carrier when enabled."""
        return extract(carrier) if self.__enabled else None


class WorkerTracing(FinalFields):
    """Trace requests with the settings selected when the worker starts."""

    __slots__ = ("__manager", "__worker_id")

    __worker_id: Final[str]
    __manager: Final[TracingManager]

    def __init__(self, worker_id: str | None = None) -> None:
        """Initialize worker tracing.

        Args:
            worker_id: Optional worker ID for identification.

        """
        self.__worker_id = worker_id or f"worker-{os.getpid()}"
        self.__manager = TracingManager(
            enabled=os.environ.get("PYPROC_TRACING_ENABLED", "false").lower() == "true",
            service_name=os.environ.get("PYPROC_SERVICE_NAME", "pyproc-worker"),
        )

    @property
    def worker_id(self) -> str:
        """Return the ID included in this worker's spans."""
        return self.__worker_id

    @property
    def manager(self) -> TracingManager:
        """Return the tracing manager shared across requests."""
        return self.__manager

    def trace_request(self, request: dict[str, Any]) -> AbstractContextManager[trace.Span | None]:
        """Create a tracing context for a request.

        Args:
            request: The incoming request.

        Returns:
            A context manager for the request span.

        """
        method_name: Final = request.get("method", "unknown")
        request_id: Final = request.get("id", 0)
        request_headers: Final = request.get("headers", {})
        attributes: Final = {
            "rpc.method": method_name,
            "rpc.request_id": request_id,
            "worker.id": self.__worker_id,
        }
        return self.__manager.span(
            f"pyproc.{method_name}",
            attributes=attributes,
            context=request_headers,
        )

    def add_response_headers(self, response: dict[str, Any]) -> None:
        """Add trace context to the response headers when enabled."""
        if self.__manager.enabled:
            response_headers: Final = response.setdefault("headers", {})
            self.__manager.inject_context(response_headers)


@cache
def get_tracing() -> WorkerTracing:
    """Initialize tracing lazily and reuse it for subsequent requests."""
    return WorkerTracing()


def extract_trace_context(request: dict[str, Any]) -> Context | None:
    """Extract W3C Trace Context from a Go request.

    Args:
        request: Dictionary containing traceparent and tracestate keys.

    Returns:
        An OpenTelemetry context, or None when OpenTelemetry is unavailable.

    """
    if not HAS_OTEL:
        return None
    trace_headers: Final = {
        "traceparent": request.get("traceparent", ""),
        "tracestate": request.get("tracestate", ""),
    }
    return extract(trace_headers)


class _TraceableMethod(Protocol[_Result_co]):
    """A named request handler whose name is also used as the span name."""

    @property
    def __name__(self) -> str: ...

    def __call__(self, request: dict[str, Any], /) -> _Result_co: ...


def trace_method(func: _TraceableMethod[_Result_co]) -> _TraceableMethod[_Result_co]:
    """Trace a method execution.

    Args:
        func: The function to trace.

    Returns:
        A wrapper that traces the request and returns the function's result.

    """

    def wrapper(request: dict[str, Any]) -> _Result_co:
        worker_tracing: Final = get_tracing()
        with worker_tracing.trace_request({"method": func.__name__, **request}):
            return func(request)

    wrapper.__name__ = func.__name__
    wrapper.__doc__ = func.__doc__
    return wrapper
