"""Require a stable Git tag to match the Go CLI and Python worker versions."""

from __future__ import annotations

import os
import re
import tomllib
from dataclasses import dataclass
from pathlib import Path
from typing import Final


@dataclass(frozen=True)
class _ReleaseVersion:
    """Compare the versions captured from a single checkout."""

    __tag: Final[str]
    __cli: Final[str | None]
    __worker: Final[str]

    def verify(self) -> None:
        """Fail the release if either source version disagrees with the tag."""
        if (
            self.__cli is None
            or self.__tag != "v" + self.__cli
            or self.__tag != "v" + self.__worker
        ):
            raise SystemExit(
                f"Inconsistent stable tag {self.__tag}, CLI or worker {self.__worker}"
            )


def main() -> None:
    """Read the release tag and both version declarations from the repository."""
    tag: Final = os.environ["GITHUB_REF_NAME"]
    project: Final = tomllib.loads(Path("worker/python/pyproject.toml").read_text())
    worker: Final = project["project"]["version"]
    source: Final = Path("cmd/pyproc/main.go").read_text()
    cli: Final = re.search(r'^const version = "([^"]+)"$', source, re.M)
    _ReleaseVersion(tag, cli[1] if cli else None, worker).verify()


if __name__ == "__main__":
    main()
