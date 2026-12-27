"""Cooperative cancellation for long-running operations invoked from Go."""

from __future__ import annotations

import inspect
import logging
import threading
from contextlib import contextmanager
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, Callable, Final, Literal

from ._final import FinalFields

if TYPE_CHECKING:
    from collections.abc import Iterator
    from types import TracebackType

    from typing_extensions import Self

logger: Final = logging.getLogger(__name__)


class CancellationError(FinalFields, Exception):
    """Exception raised when an operation is cancelled."""

    __request_id: Final[int]
    __reason: Final[str]

    def __init__(self, request_id: int, reason: str = "Operation cancelled") -> None:
        """Keep cancellation details read-only while allowing traceback updates."""
        self.__request_id = request_id
        self.__reason = reason
        super().__init__(f"Request {request_id} cancelled: {reason}")

    @property
    def request_id(self) -> int:
        """Return the ID of the cancelled request."""
        return self.__request_id

    @property
    def reason(self) -> str:
        """Return the original cancellation reason."""
        return self.__reason


@dataclass(frozen=True, eq=False, repr=False)
class _PendingRequest:
    """Keep an event and its cleanup callbacks together until unregistration."""

    cancel_event: Final[threading.Event] = field(default_factory=threading.Event)
    cleanup_callbacks: Final[list[Callable[[], object]]] = field(default_factory=list)


@dataclass(frozen=True, eq=False, repr=False)
class CancellationManager:
    """Manage the cancellation events of active requests under one lock."""

    __requests: Final[dict[int, _PendingRequest]] = field(init=False, default_factory=dict)
    __request_lock: Final[threading.RLock] = field(init=False, default_factory=threading.RLock)

    def register_request(self, request_id: int) -> threading.Event:
        """Register a new request and return its cancellation event.

        Args:
            request_id: Unique identifier for the request.

        Returns:
            An event that will be set when the request is cancelled.

        """
        with self.__request_lock:
            if request_id in self.__requests:
                logger.warning("Request %s already registered, replacing", request_id)

            request: Final = _PendingRequest()
            self.__requests[request_id] = request
            logger.debug("Registered request %s", request_id)
            return request.cancel_event

    def unregister_request(self, request_id: int) -> None:
        """Unregister a completed or cancelled request and run its callbacks.

        Args:
            request_id: Unique identifier for the request.

        """
        with self.__request_lock:
            request: Final = self.__requests.pop(request_id, None)
            if request is None:
                return
            for cleanup in request.cleanup_callbacks:
                try:
                    cleanup()
                except Exception:
                    logger.error("Cleanup callback failed for request %s", request_id)
            logger.debug("Unregistered request %s", request_id)

    def cancel_request(self, request_id: int, reason: str = "context cancelled") -> bool:
        """Cancel a specific request.

        Args:
            request_id: Unique identifier for the request.
            reason: Reason for cancellation.

        Returns:
            True only if an active request was newly cancelled.

        """
        with self.__request_lock:
            request: Final = self.__requests.get(request_id)
            if request is None:
                logger.warning("Cannot cancel unknown request %s", request_id)
                return False
            if request.cancel_event.is_set():
                logger.debug("Request %s already cancelled", request_id)
                return False
            request.cancel_event.set()
            logger.info("Cancelled request %s: %s", request_id, reason)
            return True

    def is_cancelled(self, request_id: int) -> bool:
        """Return whether an active request has been cancelled."""
        with self.__request_lock:
            request: Final = self.__requests.get(request_id)
            return request is not None and request.cancel_event.is_set()

    def add_cleanup_callback(self, request_id: int, callback: Callable[[], object]) -> None:
        """Add a callback to run when an active request is unregistered.

        Args:
            request_id: Unique identifier for the request.
            callback: Function to call during cleanup.

        """
        with self.__request_lock:
            request: Final = self.__requests.get(request_id)
            if request is not None:
                request.cleanup_callbacks.append(callback)

    @contextmanager
    def track_request(self, request_id: int) -> Iterator[threading.Event]:
        """Track a cancellable request and always unregister it on exit.

        Args:
            request_id: Unique identifier for the request.

        Yields:
            An event that will be set when the request is cancelled.

        Raises:
            CancellationError: If the request was cancelled during execution.

        """
        cancel_event: Final = self.register_request(request_id)
        try:
            yield cancel_event
            if cancel_event.is_set():
                raise CancellationError(request_id, "Request cancelled during execution")
        finally:
            self.unregister_request(request_id)

    def check_cancellation(self, request_id: int) -> None:
        """Check whether a request has been cancelled.

        Args:
            request_id: Unique identifier for the request.

        Raises:
            CancellationError: If the request has been cancelled.

        """
        if self.is_cancelled(request_id):
            raise CancellationError(request_id)


def make_cancellable(func: Callable[..., Any]) -> Callable[[dict[str, Any], threading.Event], Any]:
    """Forward a cancellation event to functions that accept it.

    Args:
        func: Function to make cancellable.

    Returns:
        A wrapper accepting a request and a cancellation event.

    """
    accepts_cancel_event: Final = "cancel_event" in inspect.signature(func).parameters

    def wrapper(request: dict[str, Any], cancel_event: threading.Event) -> Any:
        """Keep the original signature for handlers without cancellation support."""
        if accepts_cancel_event:
            return func(request, cancel_event=cancel_event)
        return func(request)

    original_name: Final = getattr(func, "__name__", wrapper.__name__)
    wrapper.__name__ = original_name
    wrapper.__doc__ = getattr(func, "__doc__", wrapper.__doc__)
    return wrapper


class _Progress:
    """Count checks without replacing the operation's fixed state."""

    __slots__ = ("iteration",)

    def __init__(self) -> None:
        self.iteration: int = 0


class CancellableOperation(FinalFields):
    """Check a shared cancellation event at a fixed interval."""

    __slots__ = ("__cancel_event", "__check_interval", "__progress")

    __cancel_event: Final[threading.Event]
    __check_interval: Final[int]
    __progress: Final[_Progress]

    def __init__(self, cancel_event: threading.Event, check_interval: int = 100) -> None:
        """Initialize a cancellable operation.

        Args:
            cancel_event: Event that signals cancellation.
            check_interval: How often to check for cancellation (iterations).

        """
        self.__cancel_event = cancel_event
        self.__check_interval = check_interval
        self.__progress = _Progress()

    @property
    def cancel_event(self) -> threading.Event:
        """Return the original event shared with the request."""
        return self.__cancel_event

    @property
    def check_interval(self) -> int:
        """Return the number of iterations between cancellation checks."""
        return self.__check_interval

    @property
    def iteration(self) -> int:
        """Return how many times the operation has checked its progress."""
        return self.__progress.iteration

    def check(self) -> None:
        """Advance the iteration counter and check for cancellation when due.

        Raises:
            CancellationError: If cancellation is observed at the configured interval.

        """
        progress: Final = self.__progress
        progress.iteration += 1
        if progress.iteration % self.__check_interval == 0 and self.__cancel_event.is_set():
            raise CancellationError(0, "Operation cancelled")

    def __enter__(self) -> Self:
        """Enter the cancellable context."""
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> Literal[False]:
        """Check once on exit without masking an exception from the operation."""
        if self.__cancel_event.is_set() and exc_type is None:
            raise CancellationError(0, "Operation cancelled at exit")
        return False
