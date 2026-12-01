"""Strict HTTP entrypoint for the AgentCore Runtime coding-agent profile.

AgentCore authenticates the invoker at the service boundary. This module
validates Hako's typed payload but does not authenticate its attempt pins; the
caller must derive them from durable Hako state and revalidate results later.
"""

from __future__ import annotations

import base64
import binascii
import importlib
import json
import os
import tempfile
import time
import uuid
from collections.abc import Mapping
from dataclasses import asdict
from datetime import UTC, datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Callable, cast

from .bedrock import ConverseClient
from .checkpoint import create_checkpoint_archive, restore_checkpoint_archive
from .execution import Attempt, propose_with_policy
from .policy import AgentCorePolicy
from .source import MAX_TAR_BYTES, load_source
from .speckit import SpecKitWorkflowAdapter
from .subprocess_protocol import (
    Invocation as SubprocessInvocation,
)
from .subprocess_protocol import (
    SubprocessProtocolError,
)
from .subprocess_protocol import (
    encode_response as encode_subprocess_response,
)
from .subprocess_protocol import (
    parse_invocation as parse_subprocess_invocation,
)

MAX_REQUEST_BYTES = 56 << 20
MAX_RESPONSE_BYTES = 12 << 20
MAX_TASK_BYTES = 64 << 10
_ATTEMPT_FIELDS = {
    "tenant_id",
    "run_id",
    "attempt_id",
    "resource_plane_id",
    "generation",
    "repository_id",
    "commit_sha",
    "source_sha256",
}


class InvocationInputError(ValueError):
    """The invocation body is malformed or exceeds its Hako contract."""


def _unique_object(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            raise InvocationInputError("duplicate JSON field")
        result[key] = value
    return result


def _reject_constant(_: str) -> None:
    raise InvocationInputError("invalid JSON number")


def parse_invocation(body: bytes) -> tuple[Attempt, bytes, str]:
    """Parse the one supported versioned Hako request; unknown keys fail."""
    if not isinstance(body, bytes) or not 1 <= len(body) <= MAX_REQUEST_BYTES:
        raise InvocationInputError("invocation body size is invalid")
    try:
        request = json.loads(
            body.decode("utf-8", "strict"),
            object_pairs_hook=_unique_object,
            parse_constant=_reject_constant,
        )
    except (UnicodeDecodeError, json.JSONDecodeError, RecursionError) as exc:
        raise InvocationInputError("invocation body is not valid JSON") from exc
    if (
        not isinstance(request, dict)
        or set(request)
        not in (
            {"schema_version", "attempt", "task", "source_archive_base64"},
            {"schema_version", "subprocess", "attempt", "task", "source_archive_base64"},
        )
        or type(request.get("schema_version")) is not int
        or request["schema_version"] != 1
    ):
        raise InvocationInputError("unsupported Hako invocation schema")
    subprocess = request.get("subprocess")
    if subprocess is not None and (
        not isinstance(subprocess, dict)
        or subprocess.get("type") != "direct"
        or set(subprocess) - {"type", "version"}
        or subprocess.get("version", "1") != "1"
    ):
        raise InvocationInputError("unsupported Hako subprocess")
    raw_attempt = request["attempt"]
    if not isinstance(raw_attempt, dict) or set(raw_attempt) != _ATTEMPT_FIELDS:
        raise InvocationInputError("Hako attempt identity is invalid")
    try:
        attempt = Attempt(**raw_attempt)
        attempt.validate()
    except (TypeError, ValueError) as exc:
        raise InvocationInputError("Hako attempt identity is invalid") from exc
    task = request["task"]
    if not isinstance(task, str) or not task.strip() or len(task.encode("utf-8")) > MAX_TASK_BYTES:
        raise InvocationInputError("Hako task text is invalid")
    archive_text = request["source_archive_base64"]
    max_encoded = 4 * ((MAX_TAR_BYTES + 2) // 3)
    if not isinstance(archive_text, str) or not 1 <= len(archive_text) <= max_encoded:
        raise InvocationInputError("Hako source archive is invalid")
    try:
        archive = base64.b64decode(archive_text, validate=True)
    except (binascii.Error, ValueError) as exc:
        raise InvocationInputError("Hako source archive is invalid") from exc
    if not 1 <= len(archive) <= MAX_TAR_BYTES:
        raise InvocationInputError("Hako source archive exceeds its size limit")
    return attempt, archive, task


class AgentCoreRuntime:
    """Application logic separated from HTTP and AWS for fake-backed tests."""

    def __init__(
        self,
        policy: AgentCorePolicy,
        client: ConverseClient,
        monotonic: Callable[[], float] = time.monotonic,
        speckit: SpecKitWorkflowAdapter | None = None,
    ):
        if not isinstance(policy, AgentCorePolicy) or client is None or monotonic is None or (
            speckit is not None and not isinstance(speckit, SpecKitWorkflowAdapter)
        ):
            raise ValueError("AgentCore runtime dependencies are required")
        # Fail at startup if the policy was directly constructed or invalid.
        policy.build_model(client)
        self.policy = policy
        self.client = client
        self.monotonic = monotonic
        self.speckit = speckit

    def invoke(self, body: bytes) -> bytes:
        started = self.monotonic()
        try:
            subprocess_request = parse_subprocess_invocation(body)
        except SubprocessProtocolError:
            subprocess_request = None
        if subprocess_request is not None:
            if self.speckit is None:
                raise InvocationInputError("Spec Kit Runtime is not configured")
            return self._invoke_speckit(subprocess_request, started)
        attempt, source_archive, task = parse_invocation(body)

        def enforce_deadline() -> None:
            if self.monotonic() - started >= self.policy.attempt_timeout_seconds:
                raise TimeoutError("AgentCore proposal deadline exceeded")

        enforce_deadline()
        result = propose_with_policy(
            attempt, source_archive, task, self.client, self.policy, deadline_check=enforce_deadline
        )
        if self.monotonic() - started >= self.policy.attempt_timeout_seconds:
            raise TimeoutError("AgentCore proposal deadline exceeded")
        draft = result.draft
        response: dict[str, Any] = {
            "schema_version": 1,
            "attempt": asdict(result.attempt),
            "draft_status": "proposal_ready" if draft.proposal is not None else "no_proposal",
            "iterations": draft.iterations,
            "tree_digest": draft.tree_digest,
            "proposal": None,
        }
        if draft.proposal is not None:
            response["proposal"] = {
                "sha256": draft.proposal.sha256,
                "data_base64": base64.b64encode(draft.proposal.data).decode("ascii"),
            }
        encoded = json.dumps(response, sort_keys=True, separators=(",", ":")).encode("utf-8")
        if len(encoded) > MAX_RESPONSE_BYTES:
            raise ValueError("AgentCore proposal response exceeds its size limit")
        return encoded

    def _invoke_speckit(self, request: SubprocessInvocation, started: float) -> bytes:
        def enforce_deadline() -> None:
            self._check_deadline(started)

        enforce_deadline()
        adapter = self.speckit
        if adapter is None:
            raise InvocationInputError("Spec Kit Runtime is not configured")
        with tempfile.TemporaryDirectory(prefix="hako-speckit-") as temporary:
            root = Path(temporary)
            workspace = root / "workspace"
            if request.mode == "start":
                if request.source_archive is None:
                    raise InvocationInputError("Spec Kit source archive is unavailable")
                load_source(request.source_archive, request.source_sha256).materialize(workspace)
                workflow = adapter.start(workspace, request.task)
            elif request.mode == "resume" and request.resume is not None:
                restore_checkpoint_archive(
                    request.resume.archive,
                    workspace,
                    expected_sha256=request.resume.manifest["archive_sha256"],
                )
                workflow = adapter.resume(
                    workspace,
                    request.resume.workflow_run_id,
                    gate_step_id=request.resume.gate_step_id,
                    decision=request.resume.decision,
                )
            else:
                raise InvocationInputError("Spec Kit invocation mode is invalid")
            enforce_deadline()
            state = workflow.state
            error_code = ""
            if state not in ("waiting_approval", "completed", "failed"):
                state = "failed"
                error_code = "subprocess_invalid_state"
            elif state == "failed":
                error_code = "subprocess_failed"
            approval = None
            if state == "waiting_approval":
                if workflow.approval is None:
                    raise InvocationInputError("Spec Kit approval gate is invalid")
                approval = {
                    "id": uuid.uuid4().hex,
                    "revision": 1,
                    "summary": workflow.approval.message,
                }
            snapshot: dict[str, Any] = {
                "schema_version": 1,
                "tenant_id": request.attempt.tenant_id,
                "run_id": request.attempt.run_id,
                "attempt_id": request.attempt.attempt_id,
                "generation": request.attempt.generation,
                "revision": 1,
                "subprocess": {"type": "speckit", "version": "1"},
                "state": state,
                "updated_at": datetime.now(UTC).isoformat().replace("+00:00", "Z"),
            }
            if workflow.current_step:
                snapshot["current_step"] = workflow.current_step
            if approval is not None:
                snapshot["approval"] = approval
            if error_code:
                snapshot["error_code"] = error_code
            checkpoint_manifest = None
            checkpoint_archive = None
            if state == "waiting_approval":
                archive = create_checkpoint_archive(workspace, max_bytes=8 << 20)
                checkpoint_archive = archive.data
                checkpoint_manifest = {
                    "schema_version": 2,
                    "tenant_id": request.attempt.tenant_id,
                    "run_id": request.attempt.run_id,
                    "attempt_id": request.attempt.attempt_id,
                    "generation": f"generation-{request.attempt.generation:03d}",
                    "subprocess": {"type": "speckit", "version": "1"},
                    "commit_sha": request.attempt.commit_sha,
                    "source_sha256": request.attempt.source_sha256,
                    "archive_sha256": archive.sha256,
                    "archive_bytes": len(archive.data),
                }
            response = encode_subprocess_response(
                request.attempt,
                workflow.run_id,
                snapshot,
                checkpoint_manifest=checkpoint_manifest,
                checkpoint_archive=checkpoint_archive,
            )
            if len(response) > MAX_RESPONSE_BYTES:
                raise ValueError("Spec Kit response exceeds its size limit")
            return response

    def _check_deadline(self, started: float) -> None:
        if self.monotonic() - started >= self.policy.attempt_timeout_seconds:
            raise TimeoutError("AgentCore attempt deadline exceeded")


def make_handler(application: AgentCoreRuntime) -> type[BaseHTTPRequestHandler]:
    if application is None:
        raise ValueError("AgentCore runtime application is required")

    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def do_GET(self) -> None:
            if self.path != "/ping":
                self._send(404, b'{"error":"not_found"}')
                return
            self._send(200, b'{"status":"Healthy"}')

        def do_POST(self) -> None:
            if self.path != "/invocations":
                self._send(404, b'{"error":"not_found"}')
                return
            if self.headers.get("Transfer-Encoding"):
                self._send(400, b'{"error":"invalid_request"}')
                return
            content_type = self.headers.get_content_type()
            if content_type != "application/json":
                self._send(415, b'{"error":"unsupported_media_type"}')
                return
            lengths = self.headers.get_all("Content-Length", [])
            if len(lengths) != 1 or not lengths[0].isascii() or not lengths[0].isdecimal():
                self._send(411, b'{"error":"content_length_required"}')
                return
            length = int(lengths[0], 10)
            if length < 1 or length > MAX_REQUEST_BYTES:
                self._send(413, b'{"error":"request_too_large"}')
                return
            body = self.rfile.read(length)
            if len(body) != length:
                self._send(400, b'{"error":"incomplete_request"}')
                return
            try:
                response = application.invoke(body)
            except InvocationInputError:
                self._send(400, b'{"error":"invalid_invocation"}')
                return
            except TimeoutError:
                self._send(504, b'{"error":"invocation_timeout"}')
                return
            except Exception:
                # Do not expose model, source, credential, or provider details.
                self._send(500, b'{"error":"invocation_failed"}')
                return
            self._send(200, response)

        def log_message(self, _format: str, *_args: Any) -> None:
            # Request metadata and model content stay out of stdout/stderr.
            return

        def _send(self, status: int, body: bytes) -> None:
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            try:
                self.wfile.write(body)
            except BrokenPipeError, ConnectionResetError:
                pass

    return Handler


def create_bedrock_client(policy: AgentCorePolicy) -> ConverseClient:
    """Create a regional Bedrock client with bounded per-request transport."""
    if not isinstance(policy, AgentCorePolicy):
        raise ValueError("validated AgentCore policy is required")
    policy.build_model(_ClientValidationOnly())
    try:
        boto3 = importlib.import_module("boto3")
        config_module = importlib.import_module("botocore.config")
    except ImportError as exc:
        raise RuntimeError("install the coding-agent runtime extra") from exc
    return cast(
        ConverseClient,
        boto3.client(
            "bedrock-runtime",
            region_name=policy.region,
            config=config_module.Config(
                connect_timeout=5, read_timeout=60, retries={"max_attempts": 1, "mode": "standard"}
            ),
        ),
    )


def configured_speckit_adapter(env: Mapping[str, str]) -> SpecKitWorkflowAdapter | None:
    cli = env.get("HAKO_SPECKIT_CLI", "")
    integration = env.get("HAKO_SPECKIT_INTEGRATION", "")
    if not cli and not integration:
        return None
    if not cli or not integration:
        raise RuntimeError("Spec Kit Runtime configuration is incomplete")
    return SpecKitWorkflowAdapter(cli=cli, integration=integration)


class _ClientValidationOnly:
    """Satisfy the adapter's non-None constructor check without AWS access."""

    def converse(self, **_kwargs: Any) -> dict[str, Any]:
        raise RuntimeError("validation-only client cannot invoke Bedrock")


def main() -> None:
    policy = AgentCorePolicy.from_deployment(os.environ)
    client = create_bedrock_client(policy)
    speckit = configured_speckit_adapter(os.environ)
    application = AgentCoreRuntime(policy, client, speckit=speckit)
    server = ThreadingHTTPServer(("0.0.0.0", 8080), make_handler(application))
    server.daemon_threads = True
    try:
        server.serve_forever()
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
