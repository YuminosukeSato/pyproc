"""Register Go contracts and serve a fixed Python worker allowlist."""

from __future__ import annotations

import inspect
import keyword
import sys
from contextlib import contextmanager
from dataclasses import InitVar, dataclass, field
from importlib import import_module
from importlib.util import find_spec
from pathlib import Path
from types import MappingProxyType
from typing import TYPE_CHECKING, Any, Callable, Final

from . import health, run_worker
from ._binding import FunctionBinding
from ._endpoints import ENDPOINTS
from ._exchange import MismatchError, Schema, load_json

if TYPE_CHECKING:
    from collections.abc import Iterator, Mapping

_MANIFEST_VERSION: Final = 1
_REQUEST_KEYS: Final = frozenset({"name", "id", "payload", "request_id"})


class RegistrationError(ValueError):
    """A startup error safe to report without application data or traceback."""


@contextmanager
def _worker_scope(
    search_path: tuple[str, ...] | None,
    *only: Callable[..., Any],
) -> Iterator[None]:
    """Scope imports, legacy decorators and bytecode settings to this worker."""
    previous_path: Final = sys.path.copy()
    previous_bytecode: Final = sys.dont_write_bytecode
    try:
        if search_path is not None:
            sys.path[:] = search_path
        sys.dont_write_bytecode = True
        with ENDPOINTS.isolated(*only):
            yield
    finally:
        sys.path[:] = previous_path
        sys.dont_write_bytecode = previous_bytecode


@dataclass(frozen=True)
class _Application:
    """Resolve synchronous functions under one trusted application root."""

    root: Final[Path]

    def _check_location(self, module: str) -> None:
        """Require a file inside the selected root for every package and module."""
        spec: Final = find_spec(module)
        if (
            not spec
            or not spec.has_location
            or not spec.origin
            or not Path(spec.origin).resolve().is_relative_to(self.root)
        ):
            raise RegistrationError("module not found in the application root")

    def resolve(self, name: str) -> Callable[..., Any]:
        """Check package parents before import and reject re-exported callables."""
        parts: Final = name.split(".")
        if "." not in name or any(
            not part.isidentifier() or keyword.iskeyword(part) for part in parts
        ):
            raise RegistrationError("invalid module or function name")
        for depth in range(1, len(parts)):
            self._check_location(".".join(parts[:depth]))
        module: Final = ".".join(parts[:-1])
        attribute: Final = parts[-1]
        target: Final = vars(import_module(module)).get(attribute)
        if (
            not inspect.isfunction(target)
            or target.__module__ != module
            or target.__qualname__ != attribute
            or inspect.iscoroutinefunction(target)
            or inspect.isgeneratorfunction(target)
            or inspect.isasyncgenfunction(target)
        ):
            raise RegistrationError("expected a module-level synchronous function")
        return target

    def bind(self, entry: dict[str, Any]) -> FunctionBinding:
        """Resolve one definition and sanitize failures crossing the import boundary."""
        inputs: Final = Schema.from_dict(entry["input"])
        output: Final = Schema.from_dict(entry["output"])
        try:
            target: Final = self.resolve(entry["name"])
        except Exception:
            raise RegistrationError("failed to load a synchronous application function") from None
        try:
            return FunctionBinding(entry["id"], target, inputs, output)
        except Exception:
            raise RegistrationError(
                "incompatible function signature, annotations or defaults",
            ) from None

    def register(self, entries: list[dict[str, Any]]) -> Registry:
        """Reject duplicate names and IDs before making the registry available."""
        bindings: Final[dict[str, FunctionBinding]] = {}
        ids: Final[set[str]] = set()
        with _worker_scope((str(self.root), *sys.path)):
            for entry in entries:
                self.__register_entry(entry, bindings, ids)
            # Imports may add dependency directories for use on later calls.
            return Registry(bindings, tuple(sys.path))

    def __register_entry(
        self,
        entry: dict[str, Any],
        bindings: dict[str, FunctionBinding],
        ids: set[str],
    ) -> None:
        """Validate each name and contract ID once before binding the function."""
        if entry.keys() != {"id", "name", "input", "output"}:
            raise RegistrationError("invalid function entry")
        name: Final[str] = entry["name"]
        identity: Final[str] = entry["id"]
        if type(identity) is not str or not identity or identity in ids or name in bindings:
            raise RegistrationError("invalid or duplicate function identity")
        identity.encode("utf-8")
        ids.add(identity)
        bindings[name] = self.bind(entry)


@dataclass(frozen=True)
class Registry:
    """An immutable snapshot of the worker's allowlist, keyed by function name."""

    bindings: InitVar[Mapping[str, FunctionBinding]]
    _search_path: Final[tuple[str, ...] | None] = field(default=None, repr=False)
    _bindings: Final[Mapping[str, FunctionBinding]] = field(init=False, repr=False)

    def __post_init__(self, bindings: Mapping[str, FunctionBinding]) -> None:
        """Detach the lookup table from the caller's mutable input."""
        object.__setattr__(self, "_bindings", MappingProxyType(dict(bindings)))

    def invoke(self, body: dict[str, Any]) -> dict[str, Any]:
        """Invoke directly with the same application environment as the worker.

        Args:
            body: Function name, contract ID, request ID and strict JSON payload.

        Returns:
            A response with both identities and either a payload or a sanitized error.

        """
        with _worker_scope(self._search_path):
            return self._dispatch(body)

    def _dispatch(self, body: dict[str, Any]) -> dict[str, Any]:
        sequence: Final = body.get("request_id") if isinstance(body, dict) else None
        if type(sequence) is not int or not 0 < sequence < 2**64:
            return self._rejected(0, "", MismatchError("$", "request ID", "invalid"))
        name: Final = body.get("name")
        binding: Final = self._bindings.get(name) if type(name) is str else None
        if (
            binding is None
            or body.keys() != _REQUEST_KEYS
            or body["id"] != binding.identity
            or type(body["payload"]) is not str
        ):
            error: Final = MismatchError("$", "registered contract", "invalid request")
            return self._rejected(sequence, binding.identity if binding else "", error)
        return {"request_id": sequence, **binding.invoke(body["payload"])}

    @staticmethod
    def _rejected(sequence: int, identity: str, error: MismatchError) -> dict[str, Any]:
        """Report a contract error without reflecting untrusted request data."""
        return {
            "request_id": sequence,
            "id": identity,
            "error": {"stage": "contract", **error.details},
        }

    def serve(self) -> None:
        """Keep the application importable across calls to the JSON worker."""
        with _worker_scope(self._search_path, health, self.pyproc_invoke):
            run_worker(codec_type="json")

    def pyproc_invoke(self, body: dict[str, Any]) -> dict[str, Any]:
        """Reuse the serving scope, including its fixed endpoints, across requests."""
        if ENDPOINTS.is_isolated:
            return self._dispatch(body)
        return self.invoke(body)


def load_registry(path: str | Path) -> Registry:
    """Read Go contracts and validate all functions before listening.

    Args:
        path: Location of the private manifest for this worker process.

    Returns:
        A registry of validated callables.

    Raises:
        RegistrationError: The manifest or Python implementation is incompatible.

    """
    try:
        manifest: Final = load_json(Path(path).read_text(encoding="utf-8"))
        if manifest.keys() != {"version", "root", "functions"}:
            raise RegistrationError("invalid manifest fields")
        if type(manifest["version"]) is not int or manifest["version"] != _MANIFEST_VERSION:
            raise RegistrationError("unsupported function manifest version")
        entries: Final = manifest["functions"]
        if not manifest["root"] or not isinstance(entries, list) or not entries:
            raise RegistrationError("expected an application root and function definitions")
        root: Final = Path(manifest["root"]).resolve(strict=True)
        if not root.is_dir():
            raise RegistrationError("invalid application directory")
        return _Application(root).register(entries)
    except RegistrationError:
        raise
    except Exception:
        raise RegistrationError("invalid function manifest or schema") from None


def serve(path: str | Path) -> None:
    """Load and run the strict worker using the original Go bootstrap entry point.

    Args:
        path: Location of the private manifest for this worker process.

    """
    load_registry(path).serve()
