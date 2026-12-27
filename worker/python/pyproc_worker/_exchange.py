"""Go function schemas and strict JSON values, independent of the outer IPC codec."""

from __future__ import annotations

import json
import math
import types
from dataclasses import dataclass
from dataclasses import field as dataclass_field
from types import MappingProxyType
from typing import Any, Final, Union, get_args, get_origin

from ._final import FinalFields

_LIMITS: Final = MappingProxyType(
    {
        f"{sign}int{bits}": (0, 2**bits - 1) if sign else (-(2 ** (bits - 1)), 2 ** (bits - 1) - 1)
        for bits in (8, 16, 32, 64)
        for sign in ("", "u")
    },
)
_TYPES: Final = MappingProxyType(
    {
        "bool": bool,
        "string": str,
        "float64": float,
        "array": list,
        "list": list,
        "map": dict,
        "struct": dict,
        **dict.fromkeys(_LIMITS, int),
    },
)
_MAX_INT_CHARS: Final = len(str(2**64 - 1))
_FLAGS: Final = frozenset({"optional", "nullable", "positional"})


class MismatchError(FinalFields, ValueError):
    """A value mismatch carrying only schema paths and fixed type descriptions."""

    __path: Final[str]
    __expected: Final[str]
    __actual: Final[str]

    def __init__(self, path: str, expected: str, actual: str) -> None:
        super().__init__(f"{path}: expected {expected}, got {actual}")
        self.__path = path
        self.__expected = expected
        self.__actual = actual

    @property
    def details(self) -> dict[str, str]:
        """Build a separate JSON object for each response."""
        return {"path": self.__path, "expected": self.__expected, "actual": self.__actual}


def _unique(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """Detect duplicate names before a dictionary could discard them."""
    obj: Final = dict(pairs)
    if len(obj) != len(pairs):
        raise MismatchError("$", "unique keys", "duplicate key")
    return obj


def _integer(token: str) -> int:
    """Bound integer parsing even on interpreters without a digit limit."""
    if len(token) > _MAX_INT_CHARS:
        raise MismatchError("$", "64-bit integer", "out of range")
    return int(token)


def load_json(payload: str) -> Any:
    """Parse JSON without coercing integers to floats or collapsing duplicate keys."""
    return json.loads(payload, object_pairs_hook=_unique, parse_int=_integer)


def _actual(value: Any) -> str:
    """Keep application-defined class names out of errors."""
    if value is None:
        return "null"
    for cls in (bool, int, float, str, list, dict):
        if type(value) is cls:
            return cls.__name__
    return "unsupported"


def _check_text(value: str, path: str) -> None:
    """Reject unmatched surrogates from JSON escapes or Python code."""
    try:
        value.encode("utf-8")
    except UnicodeEncodeError:
        raise MismatchError(path, "string", "invalid Unicode") from None


@dataclass(frozen=True)
class Field:
    """A declared struct member, including its Python argument rules."""

    name: Final[str]
    schema: Final[Schema]
    optional: Final[bool] = False
    nullable: Final[bool] = False
    positional: Final[bool] = False

    @classmethod
    def from_dict(cls, raw: dict[str, Any]) -> Field:
        """Parse one field, rejecting unknown flags and non-boolean values."""
        name: Final = raw["name"]
        if type(name) is not str or not name:
            raise ValueError("invalid field name")
        name.encode("utf-8")
        if raw.keys() - {"name", "type"} - _FLAGS or any(
            type(raw.get(flag, False)) is not bool for flag in _FLAGS
        ):
            raise ValueError("invalid field flags")
        return cls(
            name=name,
            schema=Schema.from_dict(raw["type"]),
            optional=raw.get("optional", False),
            nullable=raw.get("nullable", False),
            positional=raw.get("positional", False),
        )

    def validate(self, value: Any, path: str) -> None:
        """Validate a supplied value or Python default independently of omission."""
        if value is not None or not self.nullable:
            self.schema.validate(value, path)


@dataclass(frozen=True)
class Schema:
    """An immutable Go exchange type shared by registration and dispatch."""

    kind: Final[str]
    elem: Final[Schema | None] = None
    length: Final[int | None] = None
    fields: Final[tuple[Field, ...]] = ()
    _field_names: Final[frozenset[str]] = dataclass_field(
        init=False,
        default=frozenset(),
        repr=False,
    )

    def __post_init__(self) -> None:
        """Index field names once so every request uses the same immutable allowlist."""
        if self.kind == "struct":
            names: Final = frozenset(field.name for field in self.fields)
            if len(names) != len(self.fields):
                raise ValueError("invalid field name")
            object.__setattr__(self, "_field_names", names)

    @classmethod
    def from_dict(cls, raw: dict[str, Any]) -> Schema:
        """Parse and validate a complete manifest type before accepting calls.

        Args:
            raw: A Go schema decoded from JSON.

        Returns:
            A schema independent of the mutable manifest.

        """
        kind: Final = raw["kind"]
        if kind not in _TYPES:
            raise ValueError("unsupported type")
        keys: Final = raw.keys()
        if kind == "struct" and keys == {"kind", "fields"}:
            if not isinstance(raw["fields"], list):
                raise TypeError("invalid fields")
            return cls(kind, fields=tuple(Field.from_dict(field) for field in raw["fields"]))
        if kind == "array" and keys == {"kind", "length", "elem"}:
            length: Final = raw["length"]
            if type(length) is not int or length < 0:
                raise ValueError("invalid array length")
            return cls(kind, elem=cls.from_dict(raw["elem"]), length=length)
        if kind in {"list", "map"} and keys == {"kind", "elem"}:
            return cls(kind, elem=cls.from_dict(raw["elem"]))
        if kind not in {"struct", "array", "list", "map"} and keys == {"kind"}:
            return cls(kind)
        raise ValueError("unexpected schema key")

    def check_hint(self, hint: Any, nullable: bool = False) -> None:
        """Reject an incompatible type annotation before accepting any calls."""
        if not self.accepts_hint(hint, nullable):
            raise TypeError("incompatible type annotation")

    def accepts_hint(self, hint: Any, nullable: bool = False) -> bool:
        """Compare available type hints, including union and container arguments."""
        if hint is Any or hint is object:
            return True
        origin: Final = get_origin(hint)
        args: Final = get_args(hint)
        if origin in (Union, getattr(types, "UnionType", Union)):
            return (not nullable or type(None) in args) and any(
                self.accepts_hint(item) for item in args
            )
        if nullable or (origin or hint) is not _TYPES[self.kind]:
            return False
        if not args:
            return True
        if self.kind in {"list", "array"}:
            return self.elem is not None and self.elem.accepts_hint(args[0])
        if not _STRING.accepts_hint(args[0]):
            return False
        if self.kind == "map":
            return self.elem is not None and self.elem.accepts_hint(args[1])
        return all(field.schema.accepts_hint(args[1], field.nullable) for field in self.fields)

    def validate(self, value: Any, path: str = "$") -> None:
        """Validate an entire tree with exact built-in types and no conversion.

        Args:
            value: A JSON value, Python default or function result.
            path: A schema path containing no application-supplied keys.

        Raises:
            MismatchError: The value violates the exchange contract.

        """
        kind: Final = self.kind
        if type(value) is not _TYPES[kind]:
            raise MismatchError(path, kind, _actual(value))
        if kind in _LIMITS:
            bounds: Final = _LIMITS[kind]
            if not bounds[0] <= value <= bounds[1]:
                raise MismatchError(path, kind, "out of range")
        elif kind == "float64" and not math.isfinite(value):
            raise MismatchError(path, kind, "non-finite")
        elif kind == "string":
            _check_text(value, path)
        elif kind == "struct":
            self._validate_struct(value, path)
        elif kind in {"map", "array", "list"}:
            self._validate_items(value, path)

    def _validate_items(self, value: list[Any] | dict[str, Any], path: str) -> None:
        """Validate map keys and collection elements without leaking dynamic keys."""
        if self.elem is None:
            raise ValueError("missing element schema")
        if isinstance(value, dict):
            item_path: Final = f"{path}.*"
            for key, item in value.items():
                _STRING.validate(key, item_path)
                self.elem.validate(item, item_path)
            return
        if self.length is not None and len(value) != self.length:
            raise MismatchError(path, "array", "wrong length")
        for index, item in enumerate(value):
            self.elem.validate(item, f"{path}[{index}]")

    def _validate_struct(self, value: dict[str, Any], path: str) -> None:
        """Check names without returning arbitrary application keys in error paths."""
        if any(type(key) is not str for key in value):
            raise MismatchError(path, "string keys", "non-string key")
        for field in self.fields:
            if field.name in value:
                field.validate(value[field.name], f"{path}.{field.name}")
            elif not field.optional:
                raise MismatchError(f"{path}.{field.name}", field.schema.kind, "missing")
        if not self._field_names.issuperset(value):
            raise MismatchError(path, "declared fields", "unknown field")


_STRING: Final = Schema("string")
