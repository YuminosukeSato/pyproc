"""Cases for the read-only PyPI release preflight."""

import hashlib
import tempfile
import unittest
from pathlib import Path

from check_distribution import check


def file_record(name, kind):
    return {
        "filename": name,
        "packagetype": kind,
        "yanked": False,
        "digests": {"sha256": hashlib.sha256(b"release").hexdigest()},
    }


class DistributionTest(unittest.TestCase):
    def setUp(self):
        self.wheel = file_record("pyproc_worker-0.2.0-py3-none-any.whl", "bdist_wheel")
        self.source = file_record("pyproc_worker-0.2.0.tar.gz", "sdist")
        self.meta = {
            "info": {"name": "pyproc-worker"},
            "releases": {"0.2.0": [self.wheel, self.source]},
        }

    def test_missing_release(self):
        with self.assertRaisesRegex(ValueError, "not published"):
            check(self.meta, "0.1.0", [])

    def test_wrong_release_or_yanked(self):
        for change in ({"filename": "pyproc_worker-0.1.0.tar.gz"}, {"yanked": True}):
            with self.subTest(change=change), self.assertRaises(ValueError):
                self.meta["releases"]["0.2.0"][1] = dict(self.source, **change)
                check(self.meta, "0.2.0", [])

    def test_both_distributions_and_hashes(self):
        with tempfile.TemporaryDirectory() as folder:
            paths = [
                Path(folder) / item["filename"] for item in (self.wheel, self.source)
            ]
            for path in paths:
                path.write_bytes(b"release")
            self.assertEqual(len(check(self.meta, "0.2.0", paths)), 2)
            with self.assertRaises(ValueError):
                check(self.meta, "0.2.0", paths[:1])
            paths[1].write_bytes(b"wrong")
            with self.assertRaisesRegex(ValueError, "digest"):
                check(self.meta, "0.2.0", paths)
