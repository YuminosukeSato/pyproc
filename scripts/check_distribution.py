"""Verify a pyproc-worker release without credentials or publishing anything."""

import argparse
import hashlib
import json
import re
import sys
from pathlib import Path
from urllib.request import urlopen


def check(metadata, version, files):
    """Return the two verified release records, or reject the distribution."""
    if metadata["info"]["name"] != "pyproc-worker":
        raise ValueError("unexpected project")
    records = metadata["releases"].get(version)
    if not records:
        raise ValueError(f"pyproc-worker {version} is not published")
    expected = {
        f"pyproc_worker-{version}-py3-none-any.whl": "bdist_wheel",
        f"pyproc_worker-{version}.tar.gz": "sdist",
    }
    digests = {}
    for row in records:
        name = row["filename"]
        digest = row["digests"]["sha256"]
        if (
            row["yanked"]
            or name in digests
            or name not in expected
            or expected[name] != row["packagetype"]
            or not re.fullmatch("[0-9a-f]{64}", digest)
        ):
            raise ValueError(f"invalid or yanked release record for {name}")
        digests[name] = digest
    if digests.keys() != expected.keys():
        raise ValueError("expected both a wheel and an sdist")
    if files and (len(files) != 2 or {f.name for f in files} != expected.keys()):
        raise ValueError("provide both original distribution files")
    for path in files:
        if hashlib.sha256(path.read_bytes()).hexdigest() != digests[path.name]:
            raise ValueError(f"digest mismatch for {path.name}")
    return digests


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version")
    parser.add_argument("files", nargs="*", type=Path)
    args = parser.parse_args()
    try:
        with urlopen(
            "https://pypi.org/pypi/pyproc-worker/json", timeout=15
        ) as response:
            digests = check(json.load(response), args.version, args.files)
    except (OSError, KeyError, TypeError, ValueError) as error:
        sys.exit(f"Distribution check failed: {error}")
    print(json.dumps(digests, sort_keys=True))


if __name__ == "__main__":
    main()
