"""Cases for the read-only PyPI release preflight."""

import hashlib
import tempfile
import unittest
from pathlib import Path
from typing import Any, Final

from check_distribution import check


def file_record(name: str, kind: str) -> dict[str, Any]:
    """Build an independent PyPI record for the sample release."""
    return {
        "filename": name,
        "packagetype": kind,
        "yanked": False,
        "digests": {"sha256": hashlib.sha256(b"release").hexdigest()},
    }


class DistributionTest(unittest.TestCase):
    """Check metadata and files without sharing mutable fixtures."""

    __VERSION: Final = "0.2.0"
    __WHEEL: Final = "pyproc_worker-0.2.0-py3-none-any.whl"
    __SOURCE: Final = "pyproc_worker-0.2.0.tar.gz"

    def __metadata(self, **source_changes: Any) -> dict[str, Any]:
        """Return new release data with optional changes to the source record."""
        wheel: Final = file_record(self.__WHEEL, "bdist_wheel")
        source: Final = file_record(self.__SOURCE, "sdist") | source_changes
        return {
            "info": {"name": "pyproc-worker"},
            "releases": {self.__VERSION: [wheel, source]},
        }

    def test_missing_release(self) -> None:
        """Reject an absent release."""
        with self.assertRaisesRegex(ValueError, "not published"):
            check(self.__metadata(), "0.1.0", [])

    def test_wrong_release_or_yanked(self) -> None:
        """Reject wrong files, duplicate records, bad digests and yanked files."""
        for change in (
            {"filename": "pyproc_worker-0.1.0.tar.gz"},
            {"yanked": True},
            {"filename": self.__WHEEL, "packagetype": "bdist_wheel"},
            {"packagetype": "bdist_wheel"},
            {"digests": {"sha256": "wrong"}},
        ):
            with self.subTest(change=change), self.assertRaises(ValueError):
                check(self.__metadata(**change), self.__VERSION, [])

    def test_both_distributions_and_hashes(self) -> None:
        """Require both original files and verify each file's contents."""
        with tempfile.TemporaryDirectory() as folder:
            paths: Final = (Path(folder) / self.__WHEEL, Path(folder) / self.__SOURCE)
            for path in paths:
                path.write_bytes(b"release")
            metadata: Final = self.__metadata()
            digest: Final = hashlib.sha256(b"release").hexdigest()
            expected: Final = {path.name: digest for path in paths}
            self.assertEqual(check(metadata, self.__VERSION, paths), expected)
            self.assertEqual(check(metadata, self.__VERSION, []), expected)
            with self.assertRaises(ValueError):
                check(metadata, self.__VERSION, paths[:1])
            paths[1].write_bytes(b"wrong")
            with self.assertRaisesRegex(ValueError, "digest"):
                check(metadata, self.__VERSION, paths)
