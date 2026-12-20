import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


sys.path.insert(0, str(Path(__file__).resolve().parent))
from setup_toolchain import ensure_extension_repository


class ExtensionRepositoryTest(unittest.TestCase):
    def test_creates_independent_git_worktree_with_origin(self):
        with tempfile.TemporaryDirectory(prefix="vmake-ext-test-") as temporary:
            destination = Path(temporary) / "extensions" / "ci-arm"
            origin = "https://example.invalid/ci-arm.git"
            ensure_extension_repository(destination, origin)
            top = subprocess.run(
                ["git", "-C", str(destination), "rev-parse", "--show-toplevel"],
                check=True, capture_output=True, text=True,
            ).stdout.strip()
            self.assertEqual(os.path.normcase(str(Path(top).resolve())),
                             os.path.normcase(str(destination.resolve())))
            recorded = subprocess.run(
                ["git", "-C", str(destination), "remote", "get-url", "origin"],
                check=True, capture_output=True, text=True,
            ).stdout.strip()
            self.assertEqual(recorded, origin)
            # Idempotent and repairs an old name-only setup without origin.
            ensure_extension_repository(destination, origin)
            self.assertEqual(
                subprocess.run(
                    ["git", "-C", str(destination), "remote", "get-url", "origin"],
                    check=True, capture_output=True, text=True,
                ).stdout.strip(),
                origin,
            )


if __name__ == "__main__":
    unittest.main()
