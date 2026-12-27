"""Check the release gate against isolated CLI and worker sources."""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Final


class ReleaseVersionTest(unittest.TestCase):
    """Exercise the same command and exit status used by the release workflow."""

    @staticmethod
    def __run(tag: str, cli: str, worker: str) -> subprocess.CompletedProcess[str]:
        """Check one synthetic release without changing the checkout."""
        script: Final = Path(__file__).resolve().with_name("check_release_version.py")
        with tempfile.TemporaryDirectory() as folder:
            source: Final = Path(folder) / "cmd/pyproc/main.go"
            project: Final = Path(folder) / "worker/python/pyproject.toml"
            source.parent.mkdir(parents=True)
            project.parent.mkdir(parents=True)
            source.write_text(f"package main\n{cli}\n")
            project.write_text(f'[project]\nversion = "{worker}"\n')
            return subprocess.run(
                [sys.executable, str(script)],
                cwd=folder,
                env={**os.environ, "GITHUB_REF_NAME": tag},
                capture_output=True,
                text=True,
                check=False,
            )

    def test_matching_versions(self) -> None:
        """Accept a stable tag matching both packages."""
        result: Final = self.__run("v1.2.3", 'const version = "1.2.3"', "1.2.3")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "")

    def test_inconsistent_versions(self) -> None:
        """Reject incorrect tags, package versions and missing CLI constants."""
        for tag, cli, worker in (
            ("1.2.3", 'const version = "1.2.3"', "1.2.3"),
            ("v1.2.3", 'const version = "1.2.4"', "1.2.3"),
            ("v1.2.3", 'const version = "1.2.3"', "1.2.4"),
            ("v1.2.3", 'var version = "1.2.3"', "1.2.3"),
        ):
            with self.subTest(tag=tag, cli=cli, worker=worker):
                self.__assert_rejected(tag, cli, worker)

    def __assert_rejected(self, tag: str, cli: str, worker: str) -> None:
        """Keep the release command's failure code and diagnostic stable."""
        result: Final = self.__run(tag, cli, worker)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            result.stderr, f"Inconsistent stable tag {tag}, CLI or worker {worker}\n"
        )
