"""Exercise the same strict exchange rules as the Go client, without a socket."""

from __future__ import annotations

import json
import sys
from pathlib import Path
from typing import TYPE_CHECKING, Any, Final

import pytest

import pyproc_worker
from pyproc_worker import functions

if TYPE_CHECKING:
    from collections.abc import Iterator

INT: Final = {"kind": "int64"}
TEXT: Final = {"kind": "string"}
FLAG: Final = {"kind": "bool"}
EMPTY: Final = {"kind": "struct", "fields": []}
NAME: Final = "function_app.call"
ID: Final = "test-contract"
SEQUENCE: Final = 2**53 + 1
VALUES: Final = Path(__file__).resolve().parents[3] / "pkg/functions/testdata/values.json"


@pytest.fixture
def project(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Path]:
    """Keep each application's module cache local to a single test."""
    monkeypatch.setattr(sys, "path", sys.path.copy())
    yield tmp_path
    sys.modules.pop("function_app", None)


def manifest(
    project: Path,
    source: str = "def call(x): return x",
    inputs: dict[str, Any] = INT,
    output: dict[str, Any] = INT,
) -> Path:
    """Create an ordinary application and a separate Go-owned manifest."""
    root: Final = project / "app"
    root.mkdir(exist_ok=True)
    (root / "function_app.py").write_text(source, encoding="utf-8")
    path: Final = project / "manifest.json"
    entry: Final = {"id": ID, "name": NAME, "input": inputs, "output": output}
    config: Final = {"root": str(root), "version": 1, "functions": [entry]}
    path.write_text(json.dumps(config), encoding="utf-8")
    return path


def request(payload: str) -> dict[str, Any]:
    return {"name": NAME, "id": ID, "request_id": SEQUENCE, "payload": payload}


class TestInvocation:
    @pytest.mark.parametrize("case", json.loads(VALUES.read_text(encoding="utf-8")))
    def test_exchange_values(self, project: Path, case: dict[str, Any]) -> None:
        """Wrap structs in a list so fields stay data instead of becoming arguments."""
        schema: Final = {"kind": "list", "elem": case["schema"]}
        source: Final = "calls = 0\ndef call(x):\n    global calls\n    calls += 1\n    return x"
        registry: Final = functions.load_registry(manifest(project, source, schema, schema))
        payload: Final = "[" + case["payload"] + "]"
        reply: Final = registry.invoke(request(payload))
        assert reply["id"] == ID
        assert reply["request_id"] == SEQUENCE
        assert vars(sys.modules["function_app"])["calls"] == int(case["valid"])
        if case["valid"]:
            assert json.loads(reply["payload"]) == json.loads(payload)
            assert type(json.loads(reply["payload"])[0]) is type(json.loads(payload)[0])
        else:
            assert reply["error"]["stage"] == "input"

    def test_positional_keyword_defaults_and_null(self, project: Path) -> None:
        inputs: Final = {
            "kind": "struct",
            "fields": [
                {"name": "x", "type": INT, "positional": True},
                {"name": "flag", "type": FLAG, "optional": True},
                {"name": "y", "type": INT, "optional": True, "positional": True},
                {"name": "note", "type": TEXT, "optional": True, "nullable": True},
            ],
        }
        source: Final = """from typing import Optional
def call(x: int, /, y=7, *, flag=True, note: Optional[str]="default") -> str:
    return f"{x},{y},{flag},{note}"
"""
        registry: Final = functions.load_registry(manifest(project, source, inputs, TEXT))
        assert registry.invoke(request('{"x":0}'))["payload"] == '"0,7,True,default"'
        body: Final = request('{"x":0,"y":0,"flag":false,"note":null}')
        assert registry.invoke(body)["payload"] == '"0,0,False,None"'
        assert registry.invoke(request('{"x":0,"note":""}'))["payload"] == '"0,7,True,"'

        def check_invalid_input(payload: str) -> None:
            """Invalid calls must redact the payload and identify the failing stage."""
            reply: Final = registry.invoke(request(payload))
            assert reply["error"]["stage"] == "input"
            assert "secret" not in str(reply)

        for payload in ('{"X":1}', '{"x":null}', '{"x":0,"flag":null}', '{"x":0,"secret":"v"}'):
            check_invalid_input(payload)

    def test_omitted_positional_cannot_shift_later_arguments(self, project: Path) -> None:
        fields: Final = [
            {"name": n, "type": INT, "positional": True, "optional": True} for n in "xy"
        ]
        inputs: Final = {"kind": "struct", "fields": fields}
        path: Final = manifest(project, "def call(x=1, y=2, /): return x + y", inputs)
        registry: Final = functions.load_registry(path)
        assert registry.invoke(request("{}"))["payload"] == "3"
        assert registry.invoke(request('{"y":1}'))["error"]["stage"] == "input"

    def test_mutated_default_rechecked_before_dispatch(self, project: Path) -> None:
        fields: Final = [{"name": "x", "type": {"kind": "list", "elem": INT}, "optional": True}]
        inputs: Final = {"kind": "struct", "fields": fields}
        source: Final = 'def call(x=[]): x.append("secret"); return len(x)'
        registry: Final = functions.load_registry(manifest(project, source, inputs))
        assert registry.invoke(request("{}"))["payload"] == "1"
        reply: Final = registry.invoke(request("{}"))
        assert reply["error"]["stage"] == "input"
        assert "secret" not in str(reply)

    def test_redacted_execution_failure(
        self,
        project: Path,
        caplog: pytest.LogCaptureFixture,
    ) -> None:
        registry: Final = functions.load_registry(
            manifest(project, "def call(x): raise ValueError(x)", TEXT),
        )
        reply: Final = registry.invoke(request('"secret"'))
        assert reply["error"]["stage"] == "execution"
        assert "secret" not in str(reply) + caplog.text

    @pytest.mark.parametrize(
        ("result", "output"),
        [
            ("True", INT),
            ("1", {"kind": "float64"}),
            ("float('nan')", {"kind": "float64"}),
            ("float('inf')", {"kind": "float64"}),
            ("2**64", {"kind": "uint64"}),
            ("type('secret', (int,), {})(1)", INT),
            ("'\\ud800'", TEXT),
            ("{1: 2}", {"kind": "map", "elem": INT}),
            ("{'secret':False}", {"kind": "map", "elem": INT}),
            ("{'secret':1}", EMPTY),
            ("(1,)", {"kind": "list", "elem": INT}),
        ],
    )
    def test_wrong_output_is_not_retried(
        self,
        project: Path,
        result: str,
        output: dict[str, Any],
    ) -> None:
        source: Final = (
            f"calls = 0\ndef call():\n    global calls\n    calls += 1\n    return {result}"
        )
        registry: Final = functions.load_registry(manifest(project, source, EMPTY, output))
        reply: Final = registry.invoke(request("{}"))
        assert reply["error"]["stage"] == "output"
        assert "secret" not in str(reply)
        assert vars(sys.modules["function_app"])["calls"] == 1

    def test_nested_error_path(self, project: Path) -> None:
        item: Final = {"kind": "struct", "fields": [{"name": "count", "type": INT}]}
        field: Final = {"name": "items", "type": {"kind": "list", "elem": item}}
        output: Final = {"kind": "struct", "fields": [field]}
        source: Final = 'def call(): return {"items": [{"count":1}, {"count":2}, {"count":True}]}'
        registry: Final = functions.load_registry(manifest(project, source, EMPTY, output))
        assert registry.invoke(request("{}")) == {
            "id": ID,
            "request_id": SEQUENCE,
            "error": {
                "stage": "output",
                "path": "$.items[2].count",
                "expected": "int64",
                "actual": "bool",
            },
        }

    def test_reassigned_default_rechecked(self, project: Path) -> None:
        fields: Final = [{"name": "x", "type": INT, "optional": True}]
        inputs: Final = {"kind": "struct", "fields": fields}
        path: Final = manifest(
            project,
            "def call(x=1): call.__defaults__ = (False,); return x",
            inputs,
        )
        registry: Final = functions.load_registry(path)
        assert registry.invoke(request("{}"))["payload"] == "1"
        assert registry.invoke(request("{}"))["error"]["stage"] == "input"

    @pytest.mark.parametrize("source", ["{", "1 2", "1" * 5000, "[" * 2000])
    def test_invalid_input_is_redacted(self, project: Path, source: str) -> None:
        registry: Final = functions.load_registry(manifest(project))
        reply: Final = registry.invoke(request(source))
        assert reply["error"]["stage"] == "input"
        assert "payload" not in reply


class TestRegistration:
    @pytest.mark.parametrize(
        "source",
        [
            "def call(*, x): return x",
            "def call(x, y): return x",
            "def call(*args): return 1",
            "def call(x, **kwargs): return x",
            "async def call(x): return x",
            "def call(x): yield x",
            "async def call(x): yield x",
            "def call(x: str): return x",
            "def call(x) -> float: return x",
            "from __future__ import annotations\ndef call(x: str): return x",
            "def call(x: 'Missing'): return x",
            "class call: pass",
            "from json import loads as call",
            "def outer():\n    def nested(x): return x\n    return nested\ncall = outer()",
            'raise RuntimeError("secret")',
        ],
    )
    def test_invalid_target_rejected_before_listening(self, project: Path, source: str) -> None:
        with pytest.raises(ValueError, match=".+") as caught:
            functions.load_registry(manifest(project, source))
        assert "secret" not in str(caught.value)

    @pytest.mark.parametrize(
        ("source", "field"),
        [
            ("def call(x): return x", {"optional": True}),
            ('def call(x="secret"): return x', {"optional": True}),
            ("def call(x: int): return x", {"nullable": True}),
            ("def call(x, /): return x", {}),
            ("def call(y): return y", {"positional": True}),
            ("def call(x: list[str]): return 0", {"type": {"kind": "list", "elem": INT}}),
        ],
    )
    def test_incompatible_signature(
        self,
        project: Path,
        source: str,
        field: dict[str, Any],
    ) -> None:
        inputs: Final = {"kind": "struct", "fields": [{"name": "x", "type": INT, **field}]}
        with pytest.raises(ValueError, match=".+") as caught:
            functions.load_registry(manifest(project, source, inputs))
        assert "secret" not in str(caught.value)

    @pytest.mark.parametrize(
        "change",
        [
            {"version": True},
            {"version": 2},
            {"functions": []},
            {"root": ""},
            {"entry": {"id": ""}},
            {"entry": {"name": "os.system"}},
            {"entry": {"name": "../function_app.call"}},
            {"entry": {"input": {"kind": "int"}}},
            {"entry": {"output": {"kind": "array", "length": -1, "elem": INT}}},
            {"entry": {"input": {"kind": "list"}}},
            {"entry": {"output": {"kind": "struct", "fields": [{"name": "x", "type": INT}] * 2}}},
            {"entry": {"output": {"kind": "int64", "elem": INT}}},
        ],
    )
    def test_invalid_manifest(self, project: Path, change: dict[str, Any]) -> None:
        path: Final = manifest(project)
        data: Final = json.loads(path.read_text(encoding="utf-8"))
        if "entry" in change:
            data["functions"][0].update(change["entry"])
        else:
            data.update(change)
        path.write_text(json.dumps(data), encoding="utf-8")
        with pytest.raises(ValueError, match=".+"):
            functions.load_registry(path)

    @pytest.mark.parametrize(
        "inputs",
        [INT, {"kind": "struct", "fields": [{"name": "x", "type": INT}]}],
    )
    def test_all_applied_defaults_must_have_contracts(
        self,
        project: Path,
        inputs: dict[str, Any],
    ) -> None:
        path: Final = manifest(project, "def call(x, y=True): return x", inputs)
        with pytest.raises(functions.RegistrationError):
            functions.load_registry(path)

    @pytest.mark.parametrize(
        "source",
        [
            "from functools import wraps\ndef call(x=1): return x\n"
            "@wraps(call)\ndef call(x=False): return x",
            "import inspect\ndef call(x=False): return x\n"
            "call.__signature__ = inspect.signature(lambda x=1: x)",
            "def call(x=False): return int(x)\ncall.__text_signature__ = '(x=1)'",
        ],
    )
    def test_reject_disguised_defaults(self, project: Path, source: str) -> None:
        inputs: Final = {"kind": "struct", "fields": [{"name": "x", "type": INT, "optional": True}]}
        with pytest.raises(functions.RegistrationError):
            functions.load_registry(manifest(project, source, inputs))

    @pytest.mark.parametrize("key", ["name", "id", "extra"])
    def test_invalid_function_entries_are_rejected(self, project: Path, key: str) -> None:
        path: Final = manifest(project)
        config: Final = json.loads(path.read_text(encoding="utf-8"))
        entry: Final = config["functions"][0]
        if key == "extra":
            entry[key] = "unexpected"
        else:
            duplicate: Final = {**entry, "name": "function_app.other", "id": "another-contract"}
            duplicate[key] = entry[key]
            config["functions"].append(duplicate)
        path.write_text(json.dumps(config), encoding="utf-8")
        with pytest.raises(functions.RegistrationError, match="invalid"):
            functions.load_registry(path)


class TestRegistryIsolation:
    def test_outside_root_symlink_is_not_imported(self, project: Path) -> None:
        path: Final = manifest(project)
        app: Final = project / "app/function_app.py"
        outside: Final = project / "outside.py"
        outside.write_text("def call(x): return x", encoding="utf-8")
        app.unlink()
        app.symlink_to(outside)
        with pytest.raises(ValueError, match=".+"):
            functions.load_registry(path)
        assert "function_app" not in sys.modules

    def test_import_once_only_allowlisted_calls(self, project: Path) -> None:
        source: Final = "calls = 0\ndef call(x):\n    global calls\n    calls += 1\n    return x"
        path: Final = manifest(project, source)
        registry: Final = functions.load_registry(path)
        assert list((project / "app").iterdir()) == [project / "app/function_app.py"]
        for patch in (
            {"request_id": True},
            {"request_id": -1},
            {"id": "stale"},
            {"name": "os.getenv"},
            {"extra": 0},
            {"name": []},
        ):
            assert registry.invoke({**request("1"), **patch})["error"]["stage"] == "contract"
        assert vars(sys.modules["function_app"])["calls"] == 0
        vars(sys.modules["function_app"])["call"] = None
        assert registry.invoke(request("2")) == {
            "id": ID,
            "request_id": SEQUENCE,
            "payload": "2",
        }
        assert vars(sys.modules["function_app"])["calls"] == 1

    def test_serve_exposes_only_dispatcher_and_health(
        self,
        project: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        path: Final = manifest(
            project,
            "from pyproc_worker import expose\n@expose\ndef call(x): return x",
        )
        exposed: Final = vars(pyproc_worker)["_exposed_functions"]
        original: Final = exposed.copy()

        def run_worker(codec_type: str) -> None:
            assert codec_type == "json"
            assert set(exposed) == {"health", "pyproc_invoke"}
            assert exposed["pyproc_invoke"](request("1")) == {
                "id": ID,
                "request_id": SEQUENCE,
                "payload": "1",
            }

        monkeypatch.setattr(functions, "run_worker", run_worker)
        functions.serve(path)
        assert exposed == original

    def test_registered_endpoints_stay_fixed_during_invocation(
        self,
        project: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        """Application decorators cannot replace health even temporarily."""
        path: Final = manifest(
            project,
            """import pyproc_worker
def call(x):
    @pyproc_worker.expose
    def health(request):
        return {"status": "replaced"}
    if pyproc_worker._exposed_functions["health"] is health:
        return 0
    return x
""",
        )

        def run_worker(codec_type: str) -> None:
            assert codec_type == "json"
            exposed: Final = vars(pyproc_worker)["_exposed_functions"]
            assert exposed["pyproc_invoke"](request("1"))["payload"] == "1"

        monkeypatch.setattr(functions, "run_worker", run_worker)
        functions.serve(path)

    def test_lazy_import_cannot_add_an_endpoint(
        self,
        project: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        path: Final = manifest(project, "def call(x):\n    import lazy_helpers\n    return x")
        lazy: Final = project / "app/lazy_helpers.py"
        lazy.write_text(
            "from pyproc_worker import expose\n@expose\ndef other(x): return x",
            encoding="utf-8",
        )
        exposed: Final = vars(pyproc_worker)["_exposed_functions"]
        original_path: Final = sys.path.copy()

        def run_worker(codec_type: str) -> None:
            assert exposed["pyproc_invoke"](request("1"))["payload"] == "1"
            assert set(exposed) == {"health", "pyproc_invoke"}

        monkeypatch.setattr(functions, "run_worker", run_worker)
        try:
            functions.serve(path)
            assert sys.path == original_path
            assert not (project / "app/__pycache__").exists()
        finally:
            sys.modules.pop("lazy_helpers", None)

    def test_failed_import_restores_worker_state(self, project: Path) -> None:
        """A broken application must not change the next worker's import path or methods."""
        active: Final = vars(pyproc_worker)["_exposed_functions"]
        exposed: Final = active.copy()
        previous_path: Final = sys.path.copy()
        previous_bytecode: Final = sys.dont_write_bytecode
        source: Final = """from pyproc_worker import expose
@expose
def forbidden(x): return x
raise ValueError("private value")
"""
        with pytest.raises(functions.RegistrationError, match="failed to load"):
            functions.load_registry(manifest(project, source))
        assert sys.path == previous_path
        assert sys.dont_write_bytecode is previous_bytecode
        assert active == exposed
        assert vars(pyproc_worker)["_exposed_functions"] is active

    def test_registry_preserves_lazy_imports_and_state(self, project: Path) -> None:
        path: Final = manifest(
            project,
            "def call(x):\n    import local_rules\n    return local_rules.double(x)",
        )
        (project / "app/local_rules.py").write_text(
            "from pyproc_worker import expose\n@expose\ndef double(x): return x * 2",
            encoding="utf-8",
        )
        previous_path: Final = sys.path.copy()
        exposed: Final = vars(pyproc_worker)["_exposed_functions"]
        original: Final = exposed.copy()
        try:
            registry: Final = functions.load_registry(path)
            assert sys.path == previous_path
            assert registry.invoke(request("21"))["payload"] == "42"
            assert sys.path == previous_path
            assert exposed == original
            assert not (project / "app/__pycache__").exists()
        finally:
            sys.modules.pop("local_rules", None)

    def test_registries_do_not_share_contracts(self, project: Path) -> None:
        integers: Final = functions.load_registry(manifest(project))
        path: Final = manifest(project, inputs=TEXT, output=TEXT)
        data: Final = json.loads(path.read_text(encoding="utf-8"))
        data["functions"][0]["id"] = "text-contract"
        path.write_text(json.dumps(data), encoding="utf-8")
        strings: Final = functions.load_registry(path)
        message: Final = {**request('"42"'), "id": "text-contract"}
        assert integers.invoke(request("42"))["payload"] == "42"
        assert strings.invoke(message)["payload"] == '"42"'
        assert integers.invoke(message)["error"]["stage"] == "contract"
        assert strings.invoke(request("42"))["error"]["stage"] == "contract"
        assert integers.invoke(request("42"))["payload"] == "42"

    def test_serve_restores_state_after_exceptions(
        self,
        project: Path,
        monkeypatch: pytest.MonkeyPatch,
    ) -> None:
        path: Final = manifest(project, "def call(x):\n    import broken_rule\n    return x")
        (project / "app/broken_rule.py").write_text(
            "from pyproc_worker import expose\n@expose\ndef other(x): return x\n"
            "raise ValueError('secret')",
            encoding="utf-8",
        )
        original_path: Final = sys.path.copy()
        previous_bytecode: Final = sys.dont_write_bytecode
        exposed: Final = vars(pyproc_worker)["_exposed_functions"]
        original: Final = exposed.copy()

        def run_worker(codec_type: str) -> None:
            assert codec_type == "json"
            assert exposed["pyproc_invoke"](request("1"))["error"]["stage"] == "execution"
            assert set(exposed) == {"health", "pyproc_invoke"}
            raise RuntimeError("stopped")

        monkeypatch.setattr(functions, "run_worker", run_worker)
        with pytest.raises(RuntimeError, match="stopped"):
            functions.serve(path)
        assert sys.path == original_path
        assert sys.dont_write_bytecode is previous_bytecode
        assert exposed == original

    def test_registry_takes_an_immutable_snapshot(self) -> None:
        """The original Registry(bindings) constructor must not share its source dictionary."""
        bindings: Final[dict[str, Any]] = {}
        registry: Final = functions.Registry(bindings)
        bindings[NAME] = object()
        assert registry.invoke(request("1"))["error"]["stage"] == "contract"
        with pytest.raises(TypeError):
            vars(registry)["_bindings"][NAME] = object()

    def test_application_search_path_survives_registration(self, project: Path) -> None:
        """An existing project may configure an extra import directory at startup."""
        path: Final = manifest(
            project,
            """import sys
from pathlib import Path
sys.path.insert(0, str(Path(__file__).parent / "vendor"))

def call(x):
    import vendor_helper
    return vendor_helper.increment(x)
""",
        )
        vendor: Final = project / "app/vendor"
        vendor.mkdir()
        (vendor / "vendor_helper.py").write_text("def increment(x): return x + 1", encoding="utf-8")
        previous_path: Final = sys.path.copy()
        try:
            registry: Final = functions.load_registry(path)
            assert sys.path == previous_path
            assert registry.invoke(request("41"))["payload"] == "42"
            assert sys.path == previous_path
        finally:
            sys.modules.pop("vendor_helper", None)
