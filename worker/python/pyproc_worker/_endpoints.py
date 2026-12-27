"""Registration of Python functions exposed through the legacy worker API."""

from __future__ import annotations

import logging
from contextlib import contextmanager
from dataclasses import dataclass, field
from types import MappingProxyType
from typing import TYPE_CHECKING, Any, Callable, Final, TypeVar

if TYPE_CHECKING:
    from collections.abc import Iterator, Mapping

_logger: Final = logging.getLogger(__name__)
_Endpoint = Callable[..., Any]
_ExposedFunc = TypeVar("_ExposedFunc", bound=_Endpoint)


@dataclass(frozen=True, eq=False)
class _Endpoints:
    """Keep registration private while providing a live read-only lookup table."""

    __handlers: Final[dict[str, _Endpoint]] = field(default_factory=dict, init=False, repr=False)
    __snapshots: Final[list[dict[str, _Endpoint]]] = field(
        default_factory=list,
        init=False,
        repr=False,
    )

    @property
    def is_isolated(self) -> bool:
        """Application imports must leave the worker's active allowlist untouched."""
        return bool(self.__snapshots)

    @property
    def methods(self) -> Mapping[str, _Endpoint]:
        """Return a view that cannot add, replace or delete handlers."""
        return MappingProxyType(self.__handlers)

    def register(self, function: _ExposedFunc) -> _ExposedFunc:
        """Install an explicitly decorated function without wrapping it."""
        if self.is_isolated:
            return function
        name: Final = getattr(function, "__name__", repr(function))
        self.__handlers[name] = function
        _logger.debug("Exposed function: %s", name)
        return function

    @contextmanager
    def isolated(self, *only: _Endpoint) -> Iterator[None]:
        """Discard registrations made by application imports, even on failure."""
        self.__snapshots.append(self.__handlers.copy())
        try:
            if only:
                self.__handlers.clear()
                self.__handlers.update((handler.__name__, handler) for handler in only)
            yield
        finally:
            self.__handlers.clear()
            self.__handlers.update(self.__snapshots.pop())


ENDPOINTS: Final = _Endpoints()
METHODS: Final = ENDPOINTS.methods


def expose(func: _ExposedFunc) -> _ExposedFunc:
    """Expose a Python function to Go, preserving its identity and signature."""
    return ENDPOINTS.register(func)
