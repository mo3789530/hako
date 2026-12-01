"""Versioned Hako↔AgentCore contract for resumable Spec Kit invocations."""

from __future__ import annotations

import base64
import binascii
import datetime as dt
import hashlib
import json
import re
from dataclasses import dataclass
from typing import Any, cast

from .execution import Attempt

PROTOCOL_VERSION = 2
MAX_SOURCE_BYTES = 40 << 20
MAX_CHECKPOINT_BYTES = 8 << 20
MAX_REQUEST_BYTES = 56 << 20
MAX_RESPONSE_BYTES = 12 << 20
_ID = re.compile(r"[A-Za-z0-9_-]{1,128}\Z")
_DIGEST = re.compile(r"[0-9a-f]{64}\Z")
_COMMIT = re.compile(r"(?:[0-9a-f]{40}|[0-9a-f]{64})\Z")
_GATES = frozenset({"review-spec", "review-plan"})


class SubprocessProtocolError(ValueError):
    """The invocation does not match the versioned Subprocess contract."""


@dataclass(frozen=True)
class ResumeInput:
    workflow_run_id: str
    gate_step_id: str
    approval_id: str
    approval_revision: int
    decision: str
    manifest: dict[str, Any]
    archive: bytes


@dataclass(frozen=True)
class Invocation:
    attempt: Attempt
    task: str
    source_sha256: str
    mode: str
    source_archive: bytes | None
    resume: ResumeInput | None


def parse_invocation(body: bytes) -> Invocation:
    if not isinstance(body, bytes) or not 1 <= len(body) <= MAX_REQUEST_BYTES:
        raise SubprocessProtocolError("invalid invocation size")
    try:
        request = json.loads(
            body.decode("utf-8", "strict"),
            object_pairs_hook=_unique_object,
            parse_constant=lambda _: _raise("invalid JSON number"),
        )
    except (UnicodeDecodeError, json.JSONDecodeError, RecursionError) as exc:
        raise SubprocessProtocolError("invalid invocation JSON") from exc
    if (
        not isinstance(request, dict)
        or type(request.get("schema_version")) is not int
        or request["schema_version"] != PROTOCOL_VERSION
    ):
        raise SubprocessProtocolError("unsupported invocation schema")
    mode = request.get("mode")
    if not isinstance(mode, str) or mode not in ("start", "resume"):
        raise SubprocessProtocolError("unsupported invocation mode")
    common = {"schema_version", "subprocess", "attempt", "mode", "task", "source_sha256"}
    expected = common | (
        {"source_archive_base64"} if mode == "start" else {"resume"} if mode == "resume" else set()
    )
    if set(request) != expected:
        raise SubprocessProtocolError("invocation fields do not match mode")
    subprocess = request["subprocess"]
    if (
        not isinstance(subprocess, dict)
        or set(subprocess) != {"type", "version"}
        or subprocess != {"type": "speckit", "version": "1"}
    ):
        raise SubprocessProtocolError("unsupported subprocess")
    raw_attempt = request["attempt"]
    attempt_fields = {
        "tenant_id",
        "run_id",
        "attempt_id",
        "resource_plane_id",
        "generation",
        "repository_id",
        "commit_sha",
        "source_sha256",
    }
    if not isinstance(raw_attempt, dict) or set(raw_attempt) != attempt_fields:
        raise SubprocessProtocolError("invalid attempt identity")
    try:
        attempt = Attempt(**raw_attempt)
        attempt.validate()
    except (TypeError, ValueError) as exc:
        raise SubprocessProtocolError("invalid attempt identity") from exc
    task = request["task"]
    source_sha256 = request["source_sha256"]
    if not isinstance(task, str) or not task.strip() or len(task.encode("utf-8")) > 64 << 10:
        raise SubprocessProtocolError("invalid task")
    if (
        not isinstance(source_sha256, str)
        or not _DIGEST.fullmatch(source_sha256)
        or source_sha256 != attempt.source_sha256
    ):
        raise SubprocessProtocolError("invalid source identity")
    if mode == "start":
        source = _decode_archive(request["source_archive_base64"], MAX_SOURCE_BYTES)
        if hashlib.sha256(source).hexdigest() != source_sha256:
            raise SubprocessProtocolError("source digest mismatch")
        return Invocation(attempt, task, source_sha256, mode, source, None)
    resume = _parse_resume(request["resume"], attempt)
    return Invocation(attempt, task, source_sha256, mode, None, resume)


def encode_response(
    attempt: Attempt,
    workflow_run_id: str,
    snapshot: dict[str, Any],
    *,
    checkpoint_manifest: dict[str, Any] | None = None,
    checkpoint_archive: bytes | None = None,
) -> bytes:
    attempt.validate()
    if not isinstance(workflow_run_id, str) or not _ID.fullmatch(workflow_run_id):
        raise SubprocessProtocolError("invalid workflow run identity")
    if not isinstance(snapshot, dict):
        raise SubprocessProtocolError("invalid snapshot")
    state = _validate_snapshot(snapshot, attempt)
    if state == "waiting_approval":
        if (
            checkpoint_manifest is None
            or not isinstance(checkpoint_archive, bytes)
            or not checkpoint_archive
        ):
            raise SubprocessProtocolError("paused workflow requires a checkpoint")
        _validate_manifest(checkpoint_manifest, attempt, checkpoint_archive)
        generation = checkpoint_manifest.get("generation")
        if (
            checkpoint_manifest.get("attempt_id") != attempt.attempt_id
            or generation != f"generation-{attempt.generation:03d}"
        ):
            raise SubprocessProtocolError("paused checkpoint is not pinned to the current attempt")
    elif checkpoint_manifest is not None or checkpoint_archive is not None:
        raise SubprocessProtocolError("terminal workflow cannot publish a resume checkpoint")

    envelope: dict[str, Any] = {
        "schema_version": PROTOCOL_VERSION,
        "attempt": _attempt_dict(attempt),
        "workflow_run_id": workflow_run_id,
        "snapshot": snapshot,
    }
    if checkpoint_manifest is not None and checkpoint_archive is not None:
        envelope["checkpoint_manifest"] = checkpoint_manifest
        envelope["checkpoint_sha256"] = hashlib.sha256(checkpoint_archive).hexdigest()
        envelope["checkpoint_archive_base64"] = base64.b64encode(checkpoint_archive).decode("ascii")
    try:
        encoded = json.dumps(envelope, sort_keys=True, separators=(",", ":")).encode("utf-8")
    except (TypeError, ValueError) as exc:
        raise SubprocessProtocolError("response is not JSON encodable") from exc
    if len(encoded) > MAX_RESPONSE_BYTES:
        raise SubprocessProtocolError("response exceeds its size limit")
    return encoded


def _parse_resume(value: object, attempt: Attempt) -> ResumeInput:
    fields = {
        "workflow_run_id",
        "gate_step_id",
        "approval_id",
        "approval_revision",
        "decision",
        "manifest",
        "archive_sha256",
        "archive_base64",
    }
    if not isinstance(value, dict) or set(value) != fields:
        raise SubprocessProtocolError("invalid resume fields")
    workflow_id, gate, approval_id = (
        value["workflow_run_id"],
        value["gate_step_id"],
        value["approval_id"],
    )
    revision, decision = value["approval_revision"], value["decision"]
    if (
        not isinstance(workflow_id, str)
        or not _ID.fullmatch(workflow_id)
        or gate not in _GATES
        or not isinstance(approval_id, str)
        or not _ID.fullmatch(approval_id)
        or type(revision) is not int
        or revision < 1
        or decision not in ("approve", "reject")
    ):
        raise SubprocessProtocolError("invalid approval decision")
    archive = _decode_archive(value["archive_base64"], MAX_CHECKPOINT_BYTES)
    if value["archive_sha256"] != hashlib.sha256(archive).hexdigest():
        raise SubprocessProtocolError("checkpoint digest mismatch")
    manifest = value["manifest"]
    _validate_manifest(manifest, attempt, archive, previous=True)
    return ResumeInput(workflow_id, gate, approval_id, revision, decision, manifest, archive)


def _validate_manifest(
    manifest: object, attempt: Attempt, archive: bytes, *, previous: bool = False
) -> None:
    required = {
        "schema_version",
        "tenant_id",
        "run_id",
        "attempt_id",
        "generation",
        "subprocess",
        "commit_sha",
        "source_sha256",
        "archive_sha256",
        "archive_bytes",
    }
    optional = {"artifacts"}
    if (
        not isinstance(manifest, dict)
        or not required.issubset(manifest)
        or set(manifest) - required - optional
    ):
        raise SubprocessProtocolError("invalid checkpoint manifest")
    generation = manifest["generation"]
    match = (
        re.fullmatch(r"generation-([0-9]{1,18})", generation)
        if isinstance(generation, str)
        else None
    )
    if (
        type(manifest["schema_version"]) is not int
        or manifest["schema_version"] != 2
        or manifest["tenant_id"] != attempt.tenant_id
        or manifest["run_id"] != attempt.run_id
        or not isinstance(manifest["attempt_id"], str)
        or not _ID.fullmatch(manifest["attempt_id"])
        or not match
        or int(match.group(1)) < 1
        or previous
        and (
            manifest["attempt_id"] == attempt.attempt_id
            or int(match.group(1)) >= attempt.generation
        )
        or manifest["subprocess"] != {"type": "speckit", "version": "1"}
        or manifest["commit_sha"] != attempt.commit_sha
        or manifest["source_sha256"] != attempt.source_sha256
        or manifest["archive_sha256"] != hashlib.sha256(archive).hexdigest()
        or type(manifest["archive_bytes"]) is not int
        or manifest["archive_bytes"] != len(archive)
        or len(archive) > MAX_CHECKPOINT_BYTES
    ):
        raise SubprocessProtocolError("checkpoint manifest identity mismatch")


def _valid_approval(value: object, revision: object) -> bool:
    return (
        isinstance(value, dict)
        and set(value) == {"id", "revision", "summary"}
        and isinstance(value["id"], str)
        and bool(_ID.fullmatch(value["id"]))
        and type(revision) is int
        and type(value["revision"]) is int
        and value["revision"] == revision
        and isinstance(value["summary"], str)
        and bool(value["summary"].strip())
        and len(value["summary"].encode("utf-8")) <= 1024
    )


def _validate_snapshot(snapshot: dict[str, Any], attempt: Attempt) -> str:
    fields = {
        "schema_version",
        "tenant_id",
        "run_id",
        "attempt_id",
        "generation",
        "revision",
        "subprocess",
        "state",
        "current_step",
        "artifacts",
        "approval",
        "error_code",
        "updated_at",
    }
    required = {
        "schema_version",
        "tenant_id",
        "run_id",
        "attempt_id",
        "generation",
        "revision",
        "subprocess",
        "state",
        "updated_at",
    }
    try:
        snapshot_size = len(json.dumps(snapshot, separators=(",", ":")).encode("utf-8"))
    except (TypeError, ValueError, UnicodeEncodeError) as exc:
        raise SubprocessProtocolError("snapshot is not JSON encodable") from exc
    if snapshot_size > 1 << 20:
        raise SubprocessProtocolError("snapshot exceeds its size limit")
    if not required.issubset(snapshot) or set(snapshot) - fields:
        raise SubprocessProtocolError("snapshot fields are invalid")
    expected = {
        "schema_version": 1,
        "tenant_id": attempt.tenant_id,
        "run_id": attempt.run_id,
        "attempt_id": attempt.attempt_id,
        "generation": attempt.generation,
        "subprocess": {"type": "speckit", "version": "1"},
    }
    if any(snapshot.get(key) != value for key, value in expected.items()):
        raise SubprocessProtocolError("snapshot identity mismatch")
    if type(snapshot.get("revision")) is not int or snapshot["revision"] < 1:
        raise SubprocessProtocolError("snapshot revision is invalid")
    state = snapshot.get("state")
    if state not in ("waiting_approval", "completed", "failed"):
        raise SubprocessProtocolError("unsupported snapshot state")
    approval = snapshot.get("approval")
    if (
        (state == "waiting_approval") != (approval is not None)
        or approval is not None
        and not _valid_approval(approval, snapshot["revision"])
    ):
        raise SubprocessProtocolError("snapshot approval is invalid")
    error_code = snapshot.get("error_code", "")
    allowed_errors = {
        "subprocess_failed",
        "subprocess_start_failed",
        "subprocess_invalid_state",
        "subprocess_unsupported",
        "checkpoint_invalid",
        "checkpoint_restore_failed",
        "agentcore_invocation_unknown",
        "job_timeout",
        "agentcore_artifact_failed",
    }
    if (
        (state == "failed") != (isinstance(error_code, str) and bool(error_code))
        or error_code
        and error_code not in allowed_errors
    ):
        raise SubprocessProtocolError("snapshot error code is invalid")
    current_step = snapshot.get("current_step", "")
    if (
        not isinstance(current_step, str)
        or current_step
        and not re.fullmatch(r"[a-z][a-z0-9_-]{0,63}", current_step)
    ):
        raise SubprocessProtocolError("snapshot step is invalid")
    artifacts = snapshot.get("artifacts", [])
    if not isinstance(artifacts, list) or len(artifacts) > 128:
        raise SubprocessProtocolError("snapshot artifact list is invalid")
    seen: set[str] = set()
    allowed_kinds = {
        "logs",
        "test_report",
        "coverage",
        "sbom",
        "binary",
        "container_image",
        "agent_changes",
        "other",
    }
    for artifact in artifacts:
        if not isinstance(artifact, dict) or set(artifact) != {
            "id",
            "name",
            "kind",
            "size_bytes",
            "sha256",
            "redacted",
        }:
            raise SubprocessProtocolError("snapshot artifact metadata is invalid")
        artifact_id, name, kind = artifact["id"], artifact["name"], artifact["kind"]
        if (
            not isinstance(artifact_id, str)
            or not _ID.fullmatch(artifact_id)
            or artifact_id in seen
            or not isinstance(name, str)
            or not name.strip()
            or len(name.encode("utf-8")) > 128
            or any(char in name for char in "\\\r\n\x00")
            or name.startswith("/")
            or any(part in ("", ".", "..") for part in name.split("/"))
            or kind not in allowed_kinds
            or type(artifact["size_bytes"]) is not int
            or not 0 <= artifact["size_bytes"] <= 100 << 20
            or not isinstance(artifact["sha256"], str)
            or not _DIGEST.fullmatch(artifact["sha256"])
            or type(artifact["redacted"]) is not bool
        ):
            raise SubprocessProtocolError("snapshot artifact metadata is invalid")
        seen.add(artifact_id)
    updated_at = snapshot.get("updated_at")
    if not isinstance(updated_at, str):
        raise SubprocessProtocolError("snapshot timestamp is invalid")
    try:
        timestamp = dt.datetime.fromisoformat(updated_at.replace("Z", "+00:00"))
    except ValueError as exc:
        raise SubprocessProtocolError("snapshot timestamp is invalid") from exc
    if timestamp.tzinfo is None or timestamp.utcoffset() != dt.timedelta(0):
        raise SubprocessProtocolError("snapshot timestamp must be UTC")
    return cast(str, state)


def _decode_archive(value: object, limit: int) -> bytes:
    if not isinstance(value, str) or not value or len(value) > 4 * ((limit + 2) // 3):
        raise SubprocessProtocolError("invalid archive encoding")
    try:
        archive = base64.b64decode(value, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise SubprocessProtocolError("invalid archive encoding") from exc
    if not 1 <= len(archive) <= limit:
        raise SubprocessProtocolError("archive size is invalid")
    return archive


def _attempt_dict(attempt: Attempt) -> dict[str, Any]:
    return {
        "tenant_id": attempt.tenant_id,
        "run_id": attempt.run_id,
        "attempt_id": attempt.attempt_id,
        "resource_plane_id": attempt.resource_plane_id,
        "generation": attempt.generation,
        "repository_id": attempt.repository_id,
        "commit_sha": attempt.commit_sha,
        "source_sha256": attempt.source_sha256,
    }


def _unique_object(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            raise SubprocessProtocolError("duplicate JSON key")
        result[key] = value
    return result


def _raise(message: str) -> None:
    raise SubprocessProtocolError(message)
