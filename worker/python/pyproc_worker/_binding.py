"""Bind one synchronous Python callable to its immutable Go exchange types."""

from __future__ import annotations

import inspect
import json
from dataclasses import dataclass
from dataclasses import field as dataclass_field
from typing import Any, Callable, Final, get_type_hints

from ._exchange import Field, MismatchError, Schema, load_json


@dataclass(frozen=True)
class FunctionBinding:
    """A validated callable. The signature is checked before the first call."""

    identity: Final[str]
    target: Final[Callable[..., Any]]
    inputs: Final[Schema]
    output: Final[Schema]
    _positional: Final[tuple[str, ...]] = dataclass_field(init=False, default=(), repr=False)

    def _signature(self) -> inspect.Signature:
        """Inspect the actual callable, ignoring any wrapped function's defaults."""
        if hasattr(self.target, "__signature__") or hasattr(self.target, "__text_signature__"):
            raise ValueError("custom signatures are unsupported")
        return inspect.signature(self.target, follow_wrapped=False)

    def __post_init__(self) -> None:
        """Check positional order, parameter names, hints and optional defaults."""
        signature: Final = self._signature()
        count: Final = len(self.inputs.fields) if self.inputs.kind == "struct" else 1
        if count != len(signature.parameters):
            raise ValueError("each Python parameter needs a contract")
        for parameter in signature.parameters.values():
            if parameter.kind in (inspect.Parameter.VAR_POSITIONAL, inspect.Parameter.VAR_KEYWORD):
                raise ValueError("variadic parameters are unsupported")

        hints: Final = get_type_hints(self.target)
        self.output.check_hint(hints.get("return", Any))
        if self.inputs.kind != "struct":
            first: Final = next(iter(signature.bind(self.inputs).arguments))
            self.inputs.check_hint(hints.get(first, Any))
            return

        fields: Final = self.inputs.fields
        positional: Final = tuple(field for field in fields if field.positional)
        named: Final = {field.name: field for field in fields if not field.positional}
        bound: Final = signature.bind(*positional, **named)
        object.__setattr__(self, "_positional", tuple(field.name for field in positional))
        for name, field in bound.arguments.items():
            if name != field.name:
                raise ValueError("positional parameter name or order mismatch")
            field.schema.check_hint(hints.get(name, Any), field.nullable)
            if field.optional:
                self._validate_default(signature, field)

    @staticmethod
    def _validate_default(signature: inspect.Signature, field: Field) -> None:
        """Check both initial and subsequently reassigned Python defaults."""
        default: Final = signature.parameters[field.name].default
        if default is inspect.Parameter.empty:
            raise MismatchError(f"$.{field.name}", field.schema.kind, "missing")
        field.validate(default, f"$.{field.name}")

    def _arguments(self, payload: str) -> tuple[list[Any], dict[str, Any]]:
        """Leave omitted arguments to Python without shifting positional values."""
        value: Final = load_json(payload)
        self.inputs.validate(value)
        if self.inputs.kind != "struct":
            return [value], {}

        if len(value) != len(self.inputs.fields):
            # Defaults can be replaced or mutated between requests.
            signature: Final = self._signature()
            for field in self.inputs.fields:
                if field.name not in value:
                    self._validate_default(signature, field)

        # This dictionary belongs to the current request. The remaining
        # keys are keyword arguments once positional values are removed.
        args: Final[list[Any]] = []
        for position, name in enumerate(self._positional):
            if name in value:
                if position != len(args):
                    raise MismatchError(f"$.{name}", "consecutive arguments", "positional gap")
                args.append(value.pop(name))
        return args, value

    def invoke(self, payload: str) -> dict[str, Any]:
        """Validate input, call the target once and validate the returned value.

        Args:
            payload: The strict JSON argument text.

        Returns:
            Encoded output or a redacted input, execution or output error.

        """
        try:
            arguments: Final = self._arguments(payload)
        except MismatchError as exc:
            return self._failure("input", exc)
        except (ValueError, RecursionError):
            return self._failure("input", MismatchError("$", "JSON", "invalid"))
        try:
            result: Final = self.target(*arguments[0], **arguments[1])
        except Exception:
            return self._failure("execution", MismatchError("$", "return", "exception"))
        try:
            self.output.validate(result)
            encoded: Final = json.dumps(
                result,
                allow_nan=False,
                ensure_ascii=False,
                separators=(",", ":"),
            )
        except MismatchError as exc:
            return self._failure("output", exc)
        except Exception:
            return self._failure("output", MismatchError("$", "JSON", "invalid"))
        return {"id": self.identity, "payload": encoded}

    def _failure(self, stage: str, error: MismatchError) -> dict[str, Any]:
        """Keep application data and exception messages out of the wire reply."""
        return {"id": self.identity, "error": {"stage": stage, **error.details}}
