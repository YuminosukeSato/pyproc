"""Regression tests for the inference pilot's subprocess ownership."""

import subprocess
import tempfile
import unittest
from pathlib import Path
from typing import Final
from unittest.mock import patch

from pilot import Pilot


class TestPilot(unittest.TestCase):
    """Verify trial settings and cleanup without starting a real server."""

    def test_trial_cleanup(self) -> None:
        """Terminate the server even when replay fails."""
        with tempfile.TemporaryDirectory() as directory:
            root: Final = Path(directory)
            pilot: Final = Pilot(root, 2, 1, 50, 2)
            with self.assertRaises(AttributeError):
                setattr(pilot, "models", 2)
            with patch("subprocess.Popen") as spawn, patch("subprocess.run") as replay:
                replay.side_effect = subprocess.TimeoutExpired("run", 32)
                with patch("pilot.ready", return_value="http://127.0.0.1:8080/"):
                    with self.assertRaises(subprocess.TimeoutExpired):
                        pilot.trial(root / "inference", root / "A", "P")
                self.assertIn("50x2", replay.call_args.args[0])
                self.assertTrue(spawn.call_args.kwargs["start_new_session"])
                spawn.return_value.terminate.assert_called_once()
                spawn.return_value.wait.assert_called_once_with(timeout=30)
