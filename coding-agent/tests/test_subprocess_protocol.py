import base64
import hashlib
import json
import unittest
from pathlib import Path

from hako_coding_agent.execution import Attempt
from hako_coding_agent.subprocess_protocol import (
    PROTOCOL_VERSION,
    SubprocessProtocolError,
    encode_response,
    parse_invocation,
)


def _digest(value: bytes) -> str:
    return hashlib.sha256(value).hexdigest()


def _attempt(*, generation: int = 2) -> Attempt:
    source = b"source archive"
    return Attempt(
        "tenant_1",
        "run_1",
        f"attempt_{generation}",
        "rp_1",
        generation,
        42,
        "0123456789abcdef0123456789abcdef01234567",
        _digest(source),
    )


def _base_request(attempt: Attempt) -> dict[str, object]:
    return {
        "schema_version": PROTOCOL_VERSION,
        "subprocess": {"type": "speckit", "version": "1"},
        "attempt": {
            "tenant_id": attempt.tenant_id,
            "run_id": attempt.run_id,
            "attempt_id": attempt.attempt_id,
            "resource_plane_id": attempt.resource_plane_id,
            "generation": attempt.generation,
            "repository_id": attempt.repository_id,
            "commit_sha": attempt.commit_sha,
            "source_sha256": attempt.source_sha256,
        },
        "mode": "start",
        "task": "Implement the approved issue",
        "source_sha256": attempt.source_sha256,
        "source_archive_base64": base64.b64encode(b"source archive").decode(),
    }


def _manifest(
    attempt: Attempt, archive: bytes, *, generation: int, attempt_id: str
) -> dict[str, object]:
    return {
        "schema_version": 2,
        "tenant_id": attempt.tenant_id,
        "run_id": attempt.run_id,
        "attempt_id": attempt_id,
        "generation": f"generation-{generation:03d}",
        "subprocess": {"type": "speckit", "version": "1"},
        "commit_sha": attempt.commit_sha,
        "source_sha256": attempt.source_sha256,
        "archive_sha256": _digest(archive),
        "archive_bytes": len(archive),
    }


class SubprocessProtocolTest(unittest.TestCase):
    def test_shared_go_python_start_fixture(self):
        fixture = Path(__file__).parent / "data" / "subprocess-protocol-v2-start.json"
        parsed = parse_invocation(fixture.read_bytes())
        self.assertEqual(parsed.mode, "start")
        self.assertEqual(parsed.attempt.attempt_id, "attempt_1")
        self.assertEqual(parsed.source_archive, b"source archive")

    def test_start_request_is_attempt_and_source_bound(self):
        attempt = _attempt()
        parsed = parse_invocation(json.dumps(_base_request(attempt)).encode())
        self.assertEqual(parsed.attempt, attempt)
        self.assertEqual(parsed.mode, "start")
        self.assertEqual(parsed.source_archive, b"source archive")
        self.assertIsNone(parsed.resume)

    def test_resume_request_requires_previous_checkpoint_and_hako_decision(self):
        attempt = _attempt(generation=2)
        request = _base_request(attempt)
        request.pop("source_archive_base64")
        request["mode"] = "resume"
        checkpoint = b"previous checkpoint"
        request["resume"] = {
            "workflow_run_id": "workflow_1",
            "gate_step_id": "review-spec",
            "approval_id": "approval_1",
            "approval_revision": 3,
            "decision": "approve",
            "manifest": _manifest(attempt, checkpoint, generation=1, attempt_id="attempt_1"),
            "archive_sha256": _digest(checkpoint),
            "archive_base64": base64.b64encode(checkpoint).decode(),
        }
        parsed = parse_invocation(json.dumps(request).encode())
        self.assertEqual(parsed.mode, "resume")
        self.assertIsNone(parsed.source_archive)
        self.assertEqual(parsed.resume.archive, checkpoint)
        self.assertEqual(parsed.resume.decision, "approve")

        request["resume"]["decision"] = "publish"
        with self.assertRaises(SubprocessProtocolError):
            parse_invocation(json.dumps(request).encode())

    def test_response_binds_waiting_snapshot_to_checkpoint(self):
        attempt = _attempt()
        checkpoint = b"paused Spec Kit workflow state"
        snapshot = {
            "schema_version": 1,
            "tenant_id": attempt.tenant_id,
            "run_id": attempt.run_id,
            "attempt_id": attempt.attempt_id,
            "generation": attempt.generation,
            "revision": 1,
            "subprocess": {"type": "speckit", "version": "1"},
            "state": "waiting_approval",
            "current_step": "review-spec",
            "approval": {"id": "approval_1", "revision": 1, "summary": "Review the specification"},
            "updated_at": "2026-11-29T00:00:00Z",
        }
        encoded = encode_response(
            attempt,
            "workflow_1",
            snapshot,
            checkpoint_manifest=_manifest(
                attempt, checkpoint, generation=2, attempt_id=attempt.attempt_id
            ),
            checkpoint_archive=checkpoint,
        )
        response = json.loads(encoded)
        self.assertEqual(response["snapshot"], snapshot)
        self.assertEqual(base64.b64decode(response["checkpoint_archive_base64"]), checkpoint)

        with self.assertRaises(SubprocessProtocolError):
            encode_response(attempt, "workflow_1", snapshot)
        with self.assertRaises(SubprocessProtocolError):
            encode_response(
                attempt,
                "workflow_1",
                snapshot,
                checkpoint_manifest=_manifest(
                    attempt, checkpoint, generation=2, attempt_id=attempt.attempt_id
                ),
                checkpoint_archive=b"tampered",
            )


if __name__ == "__main__":
    unittest.main()
