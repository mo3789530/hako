import hashlib
import io
import tarfile
import tempfile
import unittest
from pathlib import Path

import zstandard

from hako_coding_agent.checkpoint import (
    create_checkpoint_archive,
    restore_checkpoint_archive,
)


class CheckpointTests(unittest.TestCase):
    def test_roundtrip_preserves_specify_state_and_executable_mode(self):
        with tempfile.TemporaryDirectory() as temp:
            workspace = Path(temp) / "source"
            workspace.mkdir()
            workflow_state = workspace / ".specify/workflows/runs/run_1/state.json"
            workflow_state.parent.mkdir(parents=True)
            workflow_state.write_text('{"status":"paused"}', encoding="utf-8")
            script = workspace / "scripts/check.sh"
            script.parent.mkdir()
            script.write_text("#!/bin/sh\n", encoding="utf-8")
            script.chmod(0o755)
            (workspace / ".git").mkdir()
            (workspace / ".git/config").write_text("private git internals", encoding="utf-8")
            (workspace / ".tmp").mkdir()
            (workspace / ".tmp/transient").write_text("discard", encoding="utf-8")

            first = create_checkpoint_archive(workspace)
            second = create_checkpoint_archive(workspace)
            self.assertEqual(first, second)
            self.assertEqual(first.sha256, hashlib.sha256(first.data).hexdigest())
            self.assertTrue(first.data.startswith(b"(\xb5/\xfd"))

            restored = Path(temp) / "restored"
            restore_checkpoint_archive(first.data, restored, expected_sha256=first.sha256)
            self.assertEqual(
                (restored / ".specify/workflows/runs/run_1/state.json").read_text(),
                '{"status":"paused"}',
            )
            self.assertEqual((restored / "scripts/check.sh").stat().st_mode & 0o777, 0o755)
            self.assertFalse((restored / ".git").exists())
            self.assertFalse((restored / ".tmp").exists())

    def test_create_rejects_symlinks_and_size_overflow(self):
        with tempfile.TemporaryDirectory() as temp:
            workspace = Path(temp) / "source"
            workspace.mkdir()
            target = workspace / "target.txt"
            target.write_text("data", encoding="utf-8")
            (workspace / "link").symlink_to(target)
            with self.assertRaises(ValueError):
                create_checkpoint_archive(workspace)
            (workspace / "link").unlink()
            with self.assertRaises(ValueError):
                create_checkpoint_archive(workspace, max_bytes=3)

    def test_restore_rejects_wrong_digest_and_unsafe_tar_path(self):
        with tempfile.TemporaryDirectory() as temp:
            workspace = Path(temp) / "source"
            workspace.mkdir()
            (workspace / "file").write_text("content", encoding="utf-8")
            archive = create_checkpoint_archive(workspace)
            with self.assertRaises(ValueError):
                restore_checkpoint_archive(
                    archive.data, Path(temp) / "wrong", expected_sha256="0" * 64
                )

            raw = io.BytesIO()
            with tarfile.open(fileobj=raw, mode="w") as tar:
                data = b"escape"
                entry = tarfile.TarInfo("../outside")
                entry.size = len(data)
                tar.addfile(entry, io.BytesIO(data))
            malicious = zstandard.ZstdCompressor().compress(raw.getvalue())
            with self.assertRaises(ValueError):
                restore_checkpoint_archive(
                    malicious,
                    Path(temp) / "unsafe",
                    expected_sha256=hashlib.sha256(malicious).hexdigest(),
                )
            self.assertFalse((Path(temp) / "outside").exists())
            self.assertFalse((Path(temp) / "unsafe").exists())

    def test_restore_requires_a_new_destination(self):
        with tempfile.TemporaryDirectory() as temp:
            workspace = Path(temp) / "source"
            workspace.mkdir()
            (workspace / "file").write_text("content", encoding="utf-8")
            archive = create_checkpoint_archive(workspace)
            destination = Path(temp) / "existing"
            destination.mkdir()
            with self.assertRaises(ValueError):
                restore_checkpoint_archive(
                    archive.data, destination, expected_sha256=archive.sha256
                )


if __name__ == "__main__":
    unittest.main()
