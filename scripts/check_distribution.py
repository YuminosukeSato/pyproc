"""Verify a pyproc-worker release without credentials or publishing anything."""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
from dataclasses import dataclass
from pathlib import Path
from types import MappingProxyType
from typing import TYPE_CHECKING, Any, Final
from urllib.request import urlopen

if TYPE_CHECKING:
    from collections.abc import Mapping, Sequence


@dataclass(frozen=True)
class _Release:
    """Verify both published records and local files for one version."""

    __version: Final[str]

    @staticmethod
    def __add_record(
        record: Mapping[str, Any],
        expected: Mapping[str, str],
        digests: dict[str, str],
    ) -> None:
        """Reject duplicate, malformed and yanked files before recording a digest."""
        name: Final = record["filename"]
        digest: Final = record["digests"]["sha256"]
        if (
            record["yanked"]
            or name in digests
            or name not in expected
            or expected[name] != record["packagetype"]
            or not re.fullmatch("[0-9a-f]{64}", digest)
        ):
            raise ValueError(f"invalid or yanked release record for {name}")
        digests[name] = digest

    def __published_digests(self, metadata: Mapping[str, Any]) -> dict[str, str]:
        """Require exactly one non-yanked record per expected distribution."""
        if metadata["info"]["name"] != "pyproc-worker":
            raise ValueError("unexpected project")
        records: Final = metadata["releases"].get(self.__version)
        if not records:
            raise ValueError(f"pyproc-worker {self.__version} is not published")
        expected: Final = MappingProxyType(
            {
                f"pyproc_worker-{self.__version}-py3-none-any.whl": "bdist_wheel",
                f"pyproc_worker-{self.__version}.tar.gz": "sdist",
            }
        )
        digests: Final[dict[str, str]] = {}
        for record in records:
            self.__add_record(record, expected, digests)
        if digests.keys() != expected.keys():
            raise ValueError("expected both a wheel and an sdist")
        return digests

    def verify(
        self,
        metadata: Mapping[str, Any],
        files: Sequence[Path],
    ) -> dict[str, str]:
        """Verify local files when supplied and return fresh digest records."""
        digests: Final = self.__published_digests(metadata)
        filenames: Final = {path.name for path in files}
        if files and (len(files) != len(digests) or filenames != digests.keys()):
            raise ValueError("provide both original distribution files")
        for path in files:
            if hashlib.sha256(path.read_bytes()).hexdigest() != digests[path.name]:
                raise ValueError(f"digest mismatch for {path.name}")
        return digests


def check(
    metadata: Mapping[str, Any],
    version: str,
    files: Sequence[Path],
) -> dict[str, str]:
    """Return the two verified release records, or reject the distribution."""
    return _Release(version).verify(metadata, files)


def main() -> None:
    """Check a release against PyPI and print its SHA-256 digests."""
    parser: Final = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version")
    parser.add_argument("files", nargs="*", type=Path)
    args: Final = parser.parse_args()
    try:
        url: Final = "https://pypi.org/pypi/pyproc-worker/json"
        with urlopen(url, timeout=15) as response:
            digests: Final = check(json.load(response), args.version, args.files)
    except (OSError, KeyError, TypeError, ValueError) as error:
        sys.exit(f"Distribution check failed: {error}")
    print(json.dumps(digests, sort_keys=True))


if __name__ == "__main__":
    main()
