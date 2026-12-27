"""Exercise the worker's parsed exchange schemas without loading an application."""

from __future__ import annotations

from dataclasses import FrozenInstanceError
from typing import Any, Final, Optional

import pytest

from pyproc_worker._exchange import Field, MismatchError, Schema


class TestExchangeSchema:
    def test_schema_is_independent_of_manifest(self) -> None:
        """Registration must leave no mutable references to the Go manifest."""
        item: Final = {"kind": "int8"}
        raw: Final = {"name": "x", "type": item, "optional": True, "positional": True}
        fields: Final = [raw]
        schema: Final = Schema.from_dict({"kind": "struct", "fields": fields})

        fields.clear()
        raw.clear()
        item.clear()

        assert schema.fields == (Field("x", Schema("int8"), optional=True, positional=True),)
        schema.validate({})
        schema.validate({"x": 1})
        with pytest.raises(MismatchError, match="expected int8, got null"):
            schema.validate({"x": None})

    def test_schema_and_field_are_frozen(self) -> None:
        """The rules used by later calls cannot change after registration."""
        schema: Final = Schema.from_dict(
            {"kind": "struct", "fields": [{"name": "x", "type": {"kind": "bool"}}]},
        )
        for instance, attribute in ((schema, "fields"), (schema.fields[0], "nullable")):
            with pytest.raises(FrozenInstanceError):
                setattr(instance, attribute, None)

    @pytest.mark.parametrize(
        "raw",
        [
            {"kind": "array", "elem": {"kind": "bool"}, "length": True},
            {"kind": "list", "elem": {"kind": "int8", "length": 1}},
            {"kind": "struct", "fields": [{"name": "", "type": {"kind": "bool"}}]},
            {"kind": "struct", "fields": [{"name": "x", "type": {"kind": "bool"}, "nullable": 1}]},
            {"kind": "struct", "fields": [{"name": "x", "type": {"kind": "bool"}, "extra": False}]},
        ],
    )
    def test_malformed_nested_schema_rejected_at_registration(self, raw: dict[str, Any]) -> None:
        """Invalid definitions cannot be hidden inside empty collections."""
        with pytest.raises(ValueError, match=".+"):
            Schema.from_dict({"kind": "map", "elem": raw})

    def test_nested_nullable_hints(self) -> None:
        """Require string keys and a value annotation covering every nullable field."""
        field: Final = {"name": "x", "type": {"kind": "int8"}, "nullable": True}
        row: Final = {"kind": "struct", "fields": [field]}
        schema: Final = Schema.from_dict({"kind": "list", "elem": {"kind": "map", "elem": row}})
        schema.check_hint(list[dict[str, dict[str, Optional[int]]]])
        schema.validate([{"key": {"x": None}}])
        for hint in (list[dict[int, Any]], list[dict[str, dict[str, int]]], list[dict[str, str]]):
            with pytest.raises(TypeError, match="incompatible type annotation"):
                schema.check_hint(hint)

    def test_map_error_path_hides_application_keys(self) -> None:
        """Retain declared paths and array indices without disclosing map keys."""
        array: Final = {"kind": "array", "length": 2, "elem": {"kind": "uint8"}}
        schema: Final = Schema.from_dict({"kind": "map", "elem": array})
        with pytest.raises(MismatchError) as caught:
            schema.validate({"secret": [1, 256]}, "$.items")
        assert isinstance(caught.value, MismatchError)
        assert caught.value.details == {
            "path": "$.items.*[1]",
            "expected": "uint8",
            "actual": "out of range",
        }
        assert "secret" not in str(caught.value)

    def test_error_details_cannot_be_replaced_or_mutated(self) -> None:
        error: Final = MismatchError("$.x", "uint8", "null")
        error.details["path"] = "other"
        assert error.details["path"] == "$.x"
        with pytest.raises(AttributeError):
            setattr(error, "details", {})  # noqa: B010 - exercise runtime write protection
