"""Go function schemas and strict JSON values, independent of the outer IPC codec."""

from __future__ import annotations

import json
import math
import types
from typing import Any, Union, get_args, get_origin

Schema = dict[str, Any]
_LIMITS = {
    f"{sign}int{bits}": (0, 2**bits - 1) if sign else (-(2 ** (bits - 1)), 2 ** (bits - 1) - 1)
    for bits in (8, 16, 32, 64)
    for sign in ("", "u")
}
_TYPES = {
    "bool": bool,
    "string": str,
    "float64": float,
    "array": list,
    "list": list,
    "map": dict,
    "struct": dict,
    **dict.fromkeys(_LIMITS, int),
}
_MAX_INT_CHARS = len(str(2**64 - 1))
_FLAGS = {"optional", "nullable", "positional"}


class MismatchError(ValueError):
    """A value mismatch carrying only schema paths and fixed type descriptions."""

    def __init__(self, path: str, expected: str, actual: str) -> None:
        super().__init__(f"{path}: expected {expected}, got {actual}")
        self.details = {"path": path, "expected": expected, "actual": actual}


def _unique(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """Detect duplicate names before a dictionary could discard them."""
    obj = dict(pairs)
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


def check_schema(schema: Schema) -> None:
    """Reject malformed schemas at startup, including unsupported nested types."""
    kind = schema["kind"]
    if kind not in _TYPES:
        raise ValueError("unsupported type")
    keys = {"kind"}
    if kind in {"map", "list", "array"}:
        keys.add("elem")
        check_schema(schema["elem"])
    if kind == "array":
        keys.add("length")
        if type(schema["length"]) is not int or schema["length"] < 0:
            raise ValueError("invalid array length")
    if kind == "struct":
        keys.add("fields")
        _check_fields(schema["fields"])
    if schema.keys() != keys:
        raise ValueError("unexpected schema key")


def _check_fields(fields: list[Schema]) -> None:
    """Check field definitions, including nested schemas."""
    if not isinstance(fields, list):
        raise TypeError("invalid fields")
    names: set[str] = set()
    for field in fields:
        name = field["name"]
        if type(name) is not str or not name or name in names:
            raise ValueError("invalid field name")
        name.encode("utf-8")
        names.add(name)
        if field.keys() - {"name", "type"} - _FLAGS or any(
            type(field.get(flag, False)) is not bool for flag in _FLAGS
        ):
            raise ValueError("invalid field flags")
        check_schema(field["type"])


def _compatible(hint: Any, schema: Schema, nullable: bool = False) -> bool:
    """Compare available type hints to the schema, including container arguments."""
    if hint is Any or hint is object:
        return True
    origin = get_origin(hint)
    args = get_args(hint)
    if origin in (Union, getattr(types, "UnionType", Union)):
        return (not nullable or type(None) in args) and any(
            _compatible(item, schema) for item in args
        )
    kind = schema["kind"]
    if nullable or (origin or hint) is not _TYPES[kind]:
        return False
    if not args:
        return True
    if kind in {"list", "array"}:
        return _compatible(args[0], schema["elem"])
    if not _compatible(args[0], {"kind": "string"}):
        return False
    if kind == "map":
        return _compatible(args[1], schema["elem"])
    return all(
        _compatible(args[1], field["type"], field.get("nullable", False))
        for field in schema["fields"]
    )


def check_hint(hint: Any, schema: Schema, nullable: bool = False) -> None:
    """Reject an incompatible type annotation before accepting any calls."""
    if not _compatible(hint, schema, nullable):
        raise TypeError("incompatible type annotation")


def _actual(value: Any) -> str:
    """Keep application-defined class names out of errors."""
    if value is None:
        return "null"
    for cls in (bool, int, float, str, list, dict):
        if type(value) is cls:
            return cls.__name__
    return "unsupported"


def check_field(field: Schema, value: Any, path: str) -> None:
    """Validate a provided field or Python default, treating null separately."""
    if value is not None or not field.get("nullable"):
        check_value(field["type"], value, path)


def _check_struct(schema: Schema, value: dict[str, Any], path: str) -> None:
    """Check names without returning arbitrary application keys in error paths."""
    if any(type(key) is not str for key in value):
        raise MismatchError(path, "string keys", "non-string key")
    seen = 0
    for field in schema["fields"]:
        name = field["name"]
        if name in value:
            check_field(field, value[name], f"{path}.{name}")
            seen += 1
        elif not field.get("optional"):
            raise MismatchError(f"{path}.{name}", field["type"]["kind"], "missing")
    if seen != len(value):
        raise MismatchError(path, "declared fields", "unknown field")


def check_value(schema: Schema, value: Any, path: str = "$") -> None:
    """Validate an entire tree with exact built-in types and no conversion."""
    kind = schema["kind"]
    if type(value) is not _TYPES[kind]:
        raise MismatchError(path, kind, _actual(value))
    if kind in _LIMITS:
        low, high = _LIMITS[kind]
        if not low <= value <= high:
            raise MismatchError(path, kind, "out of range")
    elif kind == "float64" and not math.isfinite(value):
        raise MismatchError(path, kind, "non-finite")
    elif kind == "string":
        _check_text(value, path)
    elif kind in {"array", "list"}:
        _check_list(schema, value, path)
    elif kind == "map":
        for key, item in value.items():
            check_value({"kind": "string"}, key, f"{path}.*")
            check_value(schema["elem"], item, f"{path}.*")
    elif kind == "struct":
        _check_struct(schema, value, path)


def _check_text(value: str, path: str) -> None:
    """Reject unmatched surrogates from JSON escapes or Python code."""
    try:
        value.encode("utf-8")
    except UnicodeEncodeError:
        raise MismatchError(path, "string", "invalid Unicode") from None


def _check_list(schema: Schema, value: list[Any], path: str) -> None:
    """Enforce array length without coercing tuples to lists."""
    if schema["kind"] == "array" and len(value) != schema["length"]:
        raise MismatchError(path, "array", "wrong length")
    for index, item in enumerate(value):
        check_value(schema["elem"], item, f"{path}[{index}]")
