"""Enforce the worker's per-field Final declarations on ordinary attribute writes."""

from __future__ import annotations

from typing import ClassVar, Final, get_origin


def _is_final(annotation: object) -> bool:
    """Recognize Final without evaluating optional dependency annotations."""
    if isinstance(annotation, str):
        return annotation.partition("[")[0] in {"Final", "typing.Final"}
    return annotation is Final or get_origin(annotation) is Final


class FinalFields:
    """Allow one assignment per Final field and leave other attributes writable."""

    __slots__ = ()
    __final_names: ClassVar[frozenset[str]] = frozenset()

    def __init_subclass__(cls) -> None:
        """Collect field names once, including private names mangled by Python."""
        super().__init_subclass__()
        annotations: Final = getattr(cls, "__annotations__", {})
        cls.__final_names = cls.__final_names.union(
            name for name, annotation in annotations.items() if _is_final(annotation)
        )

    def __setattr__(self, name: str, value: object) -> None:
        if name in self.__final_names and hasattr(self, name):
            raise AttributeError(f"Cannot reassign final field {name}")
        super().__setattr__(name, value)

    def __delattr__(self, name: str) -> None:
        if name in self.__final_names:
            raise AttributeError(f"Cannot delete final field {name}")
        super().__delattr__(name)
