"""Bounded, deterministic workspace checkpoints for Runtime handoff."""

from __future__ import annotations

import hashlib
import hmac
import io
import os
import re
import shutil
import stat
import tarfile
from dataclasses import dataclass
from pathlib import Path, PurePosixPath

import zstandard

MAX_CHECKPOINT_BYTES = 256 << 20
MAX_CHECKPOINT_FILES = 100_000
MAX_CHECKPOINT_PATH_BYTES = 4096
_COMPRESSED_DIRS = frozenset({".git", ".tmp"})


@dataclass(frozen=True)
class CheckpointArchive:
    data: bytes
    sha256: str


def create_checkpoint_archive(
    workspace: Path, *, max_bytes: int = MAX_CHECKPOINT_BYTES
) -> CheckpointArchive:
    """Create a deterministic tar.zst snapshot, retaining hidden workflow state.

    Git internals and ephemeral temp files are omitted. Symlinks and special
    files fail closed so a restored archive cannot escape its workspace.
    """
    root = _workspace_root(workspace)
    if isinstance(max_bytes, bool) or not isinstance(max_bytes, int) or max_bytes < 1:
        raise ValueError("invalid checkpoint size limit")

    raw = io.BytesIO()
    total_bytes = 0
    count = 0
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.PAX_FORMAT) as archive:
        for current, directories, files in os.walk(root, topdown=True, followlinks=False):
            current_path = Path(current)
            directories.sort()
            files.sort()
            retained: list[str] = []
            for name in directories:
                path = current_path / name
                info = path.lstat()
                if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
                    raise ValueError("unsupported checkpoint entry")
                if name not in _COMPRESSED_DIRS:
                    retained.append(name)
            directories[:] = retained

            for name in files:
                path = current_path / name
                info = path.lstat()
                if not stat.S_ISREG(info.st_mode):
                    raise ValueError("unsupported checkpoint entry")
                relative = path.relative_to(root).as_posix()
                if PurePosixPath(relative).parts[0] in _COMPRESSED_DIRS:
                    continue
                _validate_archive_path(relative)
                count += 1
                total_bytes += info.st_size
                if count > MAX_CHECKPOINT_FILES or total_bytes > max_bytes:
                    raise ValueError("checkpoint exceeds its size limit")
                with path.open("rb") as source:
                    content = source.read(info.st_size + 1)
                if len(content) != info.st_size:
                    raise ValueError("checkpoint changed while being archived")
                entry = tarfile.TarInfo(relative)
                entry.size = len(content)
                entry.mode = 0o755 if info.st_mode & 0o111 else 0o644
                entry.mtime = 0
                entry.uid = 0
                entry.gid = 0
                entry.uname = ""
                entry.gname = ""
                archive.addfile(entry, io.BytesIO(content))

    compressor = zstandard.ZstdCompressor(level=3, write_checksum=True, write_content_size=True)
    compressed = compressor.compress(raw.getvalue())
    if len(compressed) > max_bytes:
        raise ValueError("checkpoint exceeds its size limit")
    return CheckpointArchive(compressed, hashlib.sha256(compressed).hexdigest())


def restore_checkpoint_archive(
    data: bytes,
    destination: Path,
    *,
    expected_sha256: str,
    max_bytes: int = MAX_CHECKPOINT_BYTES,
) -> None:
    """Verify and safely expand a tar.zst checkpoint into a new directory."""
    if isinstance(max_bytes, bool) or not isinstance(max_bytes, int) or max_bytes < 1:
        raise ValueError("invalid checkpoint size limit")
    if (
        not isinstance(data, bytes)
        or not data
        or len(data) > max_bytes
        or not isinstance(expected_sha256, str)
        or not re.fullmatch(r"[0-9a-f]{64}", expected_sha256)
        or not hmac.compare_digest(hashlib.sha256(data).hexdigest(), expected_sha256)
    ):
        raise ValueError("invalid checkpoint identity")
    if not isinstance(destination, Path) or destination.exists() or destination.is_symlink():
        raise ValueError("checkpoint destination must not exist")

    destination.mkdir(mode=0o700, parents=True)
    seen: set[str] = set()
    total_bytes = 0
    try:
        max_tar_bytes = max_bytes + MAX_CHECKPOINT_FILES * 512 + 10_240
        raw = zstandard.ZstdDecompressor(max_window_size=128 << 20).decompress(
            data, max_output_size=max_tar_bytes
        )
        with tarfile.open(fileobj=io.BytesIO(raw), mode="r:") as archive:
            for entry in archive:
                if not entry.isfile() or entry.size < 0:
                    raise ValueError("unsupported checkpoint entry")
                relative = _validate_archive_path(entry.name)
                if relative in seen:
                    raise ValueError("duplicate checkpoint entry")
                seen.add(relative)
                total_bytes += entry.size
                if len(seen) > MAX_CHECKPOINT_FILES or total_bytes > max_bytes:
                    raise ValueError("checkpoint exceeds its size limit")
                target = destination.joinpath(*PurePosixPath(relative).parts)
                target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
                source = archive.extractfile(entry)
                if source is None:
                    raise ValueError("checkpoint entry is unavailable")
                remaining = entry.size
                with source, target.open("xb") as output:
                    while remaining:
                        chunk = source.read(min(64 << 10, remaining))
                        if not chunk:
                            raise ValueError("truncated checkpoint entry")
                        output.write(chunk)
                        remaining -= len(chunk)
                target.chmod(0o755 if entry.mode & 0o111 else 0o644)
    except Exception:
        shutil.rmtree(destination, ignore_errors=True)
        raise


def _workspace_root(workspace: Path) -> Path:
    if not isinstance(workspace, Path) or workspace.is_symlink():
        raise ValueError("invalid checkpoint workspace")
    root = workspace.resolve(strict=True)
    if not root.is_dir():
        raise ValueError("invalid checkpoint workspace")
    return root


def _validate_archive_path(value: str) -> str:
    try:
        encoded_size = len(value.encode("utf-8"))
    except (AttributeError, UnicodeEncodeError) as exc:
        raise ValueError("invalid checkpoint path") from exc
    path = PurePosixPath(value)
    if (
        not 1 <= encoded_size <= MAX_CHECKPOINT_PATH_BYTES
        or path.is_absolute()
        or any(part in ("", ".", "..") for part in value.split("/"))
        or "\\" in value
        or "\x00" in value
    ):
        raise ValueError("invalid checkpoint path")
    return value
