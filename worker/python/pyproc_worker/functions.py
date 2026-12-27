"""Register the Go allowlist before exposing a single JSON dispatch method."""

from __future__ import annotations

import inspect
import json
import keyword
import sys
from dataclasses import dataclass
from importlib import import_module
from importlib.util import find_spec
from pathlib import Path
from typing import Any, Callable, get_type_hints

from . import _exposed_functions, expose, health, run_worker
from ._exchange import (
    MismatchError,
    Schema,
    check_field,
    check_hint,
    check_schema,
    check_value,
    load_json,
)


class RegistrationError(ValueError):
    """A startup error safe to report without application data or traceback."""


def _target(root: Path, name: str) -> Callable[..., Any]:
    """Locate a module-level synchronous function, checking parents before import."""
    module, _, attr = name.rpartition(".")
    if not module or any(
        not part.isidentifier() or keyword.iskeyword(part) for part in name.split(".")
    ):
        raise RegistrationError("invalid module or function name")
    prefix = ""
    for part in module.split("."):
        prefix = f"{prefix}.{part}" if prefix else part
        spec = find_spec(prefix)
        if (
            not spec
            or not spec.has_location
            or not spec.origin
            or not Path(spec.origin).resolve().is_relative_to(root)
        ):
            raise RegistrationError("module not found in the application root")
    fn = vars(import_module(module)).get(attr)
    if (
        not inspect.isfunction(fn)
        or fn.__module__ != module
        or fn.__qualname__ != attr
        or inspect.iscoroutinefunction(fn)
        or inspect.isgeneratorfunction(fn)
        or inspect.isasyncgenfunction(fn)
    ):
        raise RegistrationError("expected a module-level synchronous function")
    return fn


def _signature(fn: Callable[..., Any]) -> inspect.Signature:
    """Inspect the real callable, rejecting advertised replacement signatures."""
    if hasattr(fn, "__signature__") or hasattr(fn, "__text_signature__"):
        raise RegistrationError("custom signatures are unsupported")
    return inspect.signature(fn, follow_wrapped=False)


def _bind(fn: Callable[..., Any], inputs: Schema, output: Schema) -> None:
    """Bind placeholders to detect missing, shifted and incompatible arguments."""
    signature = _signature(fn)
    count = len(inputs["fields"]) if inputs["kind"] == "struct" else 1
    if count != len(signature.parameters):
        raise RegistrationError("each Python parameter needs a contract")
    for parameter in signature.parameters.values():
        if parameter.kind in (inspect.Parameter.VAR_POSITIONAL, inspect.Parameter.VAR_KEYWORD):
            raise RegistrationError("variadic parameters are unsupported")
    hints = get_type_hints(fn)
    check_hint(hints.get("return", Any), output)
    if inputs["kind"] != "struct":
        bound = signature.bind(inputs)
        first = next(iter(bound.arguments))
        check_hint(hints.get(first, Any), inputs)
        return

    fields = inputs["fields"]
    args = [field for field in fields if field.get("positional")]
    kwargs = {field["name"]: field for field in fields if not field.get("positional")}
    bound = signature.bind(*args, **kwargs)
    for name, field in bound.arguments.items():
        if name != field["name"]:
            raise RegistrationError("positional parameter name or order mismatch")
        check_hint(hints.get(name, Any), field["type"], field.get("nullable", False))
        if field.get("optional"):
            default = signature.parameters[name].default
            if default is inspect.Parameter.empty:
                raise RegistrationError("optional parameter needs a Python default")
            check_field(field, default, f"$.{name}")


@dataclass(frozen=True)
class _Function:
    """A pre-bound callable and its trusted Go exchange metadata."""

    identity: str
    target: Callable[..., Any]
    inputs: Schema
    output: Schema

    def arguments(self, payload: str) -> tuple[list[Any], dict[str, Any]]:
        """Check the full input, leaving omitted arguments to Python."""
        value = load_json(payload)
        check_value(self.inputs, value)
        if self.inputs["kind"] != "struct":
            return [value], {}
        args = []
        kwargs = {}
        parameters = (
            _signature(self.target).parameters if len(value) != len(self.inputs["fields"]) else {}
        )
        gap = False
        for field in self.inputs["fields"]:
            name = field["name"]
            if name not in value:
                # A mutable default may have changed since registration.
                check_field(field, parameters[name].default, f"$.{name}")
                gap = gap or field.get("positional", False)
            elif field.get("positional"):
                if gap:
                    raise MismatchError(f"$.{name}", "consecutive arguments", "positional gap")
                args.append(value[name])
            else:
                kwargs[name] = value[name]
        return args, kwargs


def _failure(identity: str, stage: str, error: MismatchError) -> dict[str, Any]:
    """Return only the trusted contract ID, stage and safe schema details."""
    return {"id": identity, "error": {"stage": stage, **error.details}}


class Registry:
    """A process-local allowlist, with no dynamic imports on request paths."""

    def __init__(self, bindings: dict[str, _Function]) -> None:
        self._bindings = bindings

    def invoke(self, body: dict[str, Any]) -> dict[str, Any]:
        """Validate one call and report which side of dispatch failed.

        Args:
            body: The method name, contract ID, request ID and strict JSON payload.

        Returns:
            The registered ID with either JSON result text or a sanitized failure.

        """
        sequence = body.get("request_id") if isinstance(body, dict) else None
        if type(sequence) is not int or not 0 < sequence < 2**64:
            return {
                "request_id": 0,
                **_failure("", "contract", MismatchError("$", "request ID", "invalid")),
            }
        return {"request_id": sequence, **self._dispatch(body)}

    def _dispatch(self, body: dict[str, Any]) -> dict[str, Any]:
        name = body.get("name")
        fn = self._bindings.get(name) if type(name) is str else None
        if (
            fn is None
            or body.keys() != {"name", "id", "payload", "request_id"}
            or body["id"] != fn.identity
            or type(body["payload"]) is not str
        ):
            error = MismatchError("$", "registered contract", "invalid request")
            return _failure(fn.identity if fn else "", "contract", error)
        try:
            args, kwargs = fn.arguments(body["payload"])
        except MismatchError as exc:
            return _failure(fn.identity, "input", exc)
        except (ValueError, RecursionError):
            return _failure(fn.identity, "input", MismatchError("$", "JSON", "invalid"))
        try:
            value = fn.target(*args, **kwargs)
        except Exception:
            return _failure(fn.identity, "execution", MismatchError("$", "return", "exception"))
        try:
            check_value(fn.output, value)
            payload = json.dumps(value, allow_nan=False, ensure_ascii=False, separators=(",", ":"))
        except MismatchError as exc:
            return _failure(fn.identity, "output", exc)
        except Exception:
            return _failure(fn.identity, "output", MismatchError("$", "JSON", "invalid"))
        return {"id": fn.identity, "payload": payload}


def _register(root: Path, entries: list[dict[str, Any]]) -> Registry:
    """Resolve each allowlisted name and bind it exactly once."""
    bindings: dict[str, _Function] = {}
    ids: set[str] = set()
    for entry in entries:
        if entry.keys() != {"id", "name", "input", "output"}:
            raise RegistrationError("invalid function entry")
        name, identity = entry["name"], entry["id"]
        if type(identity) is not str or not identity or identity in ids or name in bindings:
            raise RegistrationError("invalid or duplicate function identity")
        identity.encode("utf-8")
        ids.add(identity)
        inputs, output = entry["input"], entry["output"]
        check_schema(inputs)
        check_schema(output)
        try:
            target = _target(root, name)
        except Exception:
            raise RegistrationError("failed to load a synchronous application function") from None
        try:
            _bind(target, inputs, output)
        except Exception:
            raise RegistrationError(
                "incompatible function signature, annotations or defaults",
            ) from None
        bindings[name] = _Function(identity, target, inputs, output)
    return Registry(bindings)


def load_registry(path: str | Path) -> Registry:
    """Load trusted Go contracts and validate all functions before listening.

    Args:
        path: Location of the private manifest for this worker process.

    Returns:
        A registry of validated callables.

    Raises:
        RegistrationError: The manifest or Python implementation is incompatible.

    """
    try:
        manifest = load_json(Path(path).read_text(encoding="utf-8"))
        if manifest.keys() != {"version", "root", "functions"}:
            raise RegistrationError("invalid manifest fields")
        if type(manifest["version"]) is not int or manifest["version"] != 1:
            raise RegistrationError("unsupported function manifest version")
        if (
            not manifest["root"]
            or not isinstance(manifest["functions"], list)
            or not manifest["functions"]
        ):
            raise RegistrationError("expected an application root and function definitions")
        root = Path(manifest["root"]).resolve(strict=True)
        if not root.is_dir():
            raise RegistrationError("invalid application directory")
        # Keep the application importable for lazy dependencies during execution.
        sys.path.insert(0, str(root))
        previous = sys.dont_write_bytecode
        sys.dont_write_bytecode = True
        try:
            return _register(root, manifest["functions"])
        finally:
            sys.dont_write_bytecode = previous
    except RegistrationError:
        raise
    except Exception:
        raise RegistrationError("invalid function manifest or schema") from None


def serve(path: str | Path) -> None:
    """Run a strict JSON worker without exposing methods from application imports.

    Args:
        path: Location of the private manifest for this worker process.

    """
    legacy = _exposed_functions.copy()
    previous_path, previous_bytecode = sys.path.copy(), sys.dont_write_bytecode
    sys.dont_write_bytecode = True
    try:
        registry = load_registry(path)
        _exposed_functions.clear()
        expose(health)

        @expose
        def pyproc_invoke(body: dict[str, Any]) -> dict[str, Any]:
            """Dispatch through the immutable application allowlist."""
            try:
                return registry.invoke(body)
            finally:
                # Lazy application imports can also run legacy @expose decorators.
                _exposed_functions.clear()
                _exposed_functions.update(methods)

        methods = _exposed_functions.copy()
        run_worker(codec_type="json")
    finally:
        _exposed_functions.clear()
        _exposed_functions.update(legacy)
        sys.path[:] = previous_path
        sys.dont_write_bytecode = previous_bytecode
