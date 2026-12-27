"""Launch one Python worker using only Go's private startup directory."""

from __future__ import annotations

import os
import sys
from importlib.util import find_spec
from pathlib import Path
from typing import Final, NoReturn


class _Launcher:
    """Keep the selected runtime and manifest location fixed for this process."""

    __slots__ = ("__directory", "__runtime")

    def __init__(self, directory: Path, runtime: str | None) -> None:
        self.__directory: Final = directory
        self.__runtime: Final = runtime

    def __reject(self, reason: str) -> NoReturn:
        """Report only the safe startup error to the parent process."""
        (self.__directory / "failure").write_text(reason, encoding="utf-8")
        raise SystemExit(1)

    def __select_runtime(self) -> None:
        if not self.__runtime:
            return
        sys.path.insert(0, self.__runtime)
        runtime: Final = Path(self.__runtime).resolve()
        spec: Final = find_spec("pyproc_worker")
        if (
            not spec
            or not spec.origin
            or not Path(spec.origin).resolve().is_relative_to(runtime)
        ):
            self.__reject("matching pyproc-worker required in selected runtime")

    def run(self) -> None:
        """Import the worker before allowing any application imports."""
        try:
            self.__select_runtime()
            from pyproc_worker.functions import RegistrationError, serve
        except Exception:
            self.__reject("matching pyproc-worker required")

        try:
            serve(self.__directory / "manifest.json")
        except RegistrationError as error:
            self.__reject(str(error))
        except Exception:
            self.__reject("worker failed to start or serve")


if __name__ == "__main__":
    _Launcher(
        Path(__file__).resolve().parent, os.environ.get("PYPROC_FUNCTION_RUNTIME")
    ).run()
