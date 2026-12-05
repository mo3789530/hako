"""Narrow adapter for the pinned Spec Kit SDD workflow.

Spec Kit owns workflow progression and its persisted run state. Hako owns the
attempt workspace, checkpoint lifecycle, approval authorization, and runtime
budget. This module only constructs fixed CLI invocations and projects the
workflow's machine-readable status into a bounded public shape.
"""

from __future__ import annotations

import json
import re
import subprocess
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Protocol

_ID = re.compile(r"[A-Za-z0-9_-]{1,128}\Z")
_STEP = re.compile(r"[a-z][a-z0-9_-]{0,63}\Z")
_INTEGRATIONS = frozenset({"claude", "codex"})
_GATE_INPUTS = {
    "review-spec": "speckit_review_spec_verdict",
    "review-plan": "speckit_review_plan_verdict",
}
_MAX_TASK_BYTES = 64 << 10
_MAX_STDOUT_BYTES = 1 << 20


class SpecKitError(RuntimeError):
    """A fixed, non-sensitive adapter failure."""


class CommandRunner(Protocol):
    def run(
        self,
        argv: Sequence[str],
        *,
        cwd: Path,
        env: Mapping[str, str],
        timeout_seconds: int,
    ) -> bytes: ...


class LocalCommandRunner:
    """Run one argv without a shell and keep stderr away from public results."""

    def run(
        self,
        argv: Sequence[str],
        *,
        cwd: Path,
        env: Mapping[str, str],
        timeout_seconds: int,
    ) -> bytes:
        try:
            completed = subprocess.run(
                list(argv),
                cwd=cwd,
                env=dict(env),
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL,
                timeout=timeout_seconds,
                check=False,
                shell=False,
            )
        except (OSError, subprocess.TimeoutExpired) as exc:
            raise SpecKitError("Spec Kit workflow command failed") from exc
        if completed.returncode != 0 or len(completed.stdout) > _MAX_STDOUT_BYTES:
            raise SpecKitError("Spec Kit workflow command failed")
        return completed.stdout


@dataclass(frozen=True)
class ApprovalGate:
    step_id: str
    message: str


@dataclass(frozen=True)
class SpecKitResult:
    run_id: str
    state: str
    current_step: str
    approval: ApprovalGate | None = None


class SpecKitWorkflowAdapter:
    """Run only the bundled ``speckit`` workflow through a fixed integration.

    ``integration`` and ``cli`` come from trusted deployment configuration,
    never from task text or a caller-provided command. Approval decisions must
    be authorized by Hako before ``resume`` is called.
    """

    def __init__(
        self,
        *,
        cli: str,
        integration: str,
        runner: CommandRunner | None = None,
        runtime_env: Mapping[str, str] | None = None,
        timeout_seconds: int = 900,
    ):
        if (
            not isinstance(cli, str)
            or not Path(cli).is_absolute()
            or integration not in _INTEGRATIONS
            or isinstance(timeout_seconds, bool)
            or not isinstance(timeout_seconds, int)
            or not 1 <= timeout_seconds <= 900
            or runtime_env is not None
            and any(
                not isinstance(key, str)
                or not re.fullmatch(r"[A-Z][A-Z0-9_]{0,63}", key)
                or not isinstance(value, str)
                or len(value) > 8192
                for key, value in runtime_env.items()
            )
        ):
            raise ValueError("invalid Spec Kit adapter configuration")
        self.cli = cli
        self.integration = integration
        self.runner = runner or LocalCommandRunner()
        self.runtime_env = dict(runtime_env or {})
        self.timeout_seconds = timeout_seconds

    def start(self, workspace: Path, task: str) -> SpecKitResult:
        cwd = self._workspace(workspace)
        if (
            not isinstance(task, str)
            or not task.strip()
            or len(task.encode("utf-8")) > _MAX_TASK_BYTES
        ):
            raise ValueError("invalid Spec Kit task")
        payload = self._invoke(
            cwd,
            "workflow",
            "run",
            "speckit",
            "--json",
            "--input",
            f"integration={self.integration}",
            "--input",
            f"spec={task}",
        )
        return self._result(cwd, payload)

    def resume(
        self,
        workspace: Path,
        run_id: str,
        *,
        gate_step_id: str,
        decision: str,
    ) -> SpecKitResult:
        cwd = self._workspace(workspace)
        if not isinstance(run_id, str) or not _ID.fullmatch(run_id):
            raise ValueError("invalid Spec Kit run ID")
        input_name = _GATE_INPUTS.get(gate_step_id)
        if input_name is None or decision not in ("approve", "reject"):
            raise ValueError("invalid Spec Kit approval")
        status = self._invoke(cwd, "workflow", "status", run_id, "--json")
        if status.get("run_id") != run_id or status.get("status") != "paused":
            raise SpecKitError("Spec Kit workflow is not waiting for approval")
        gate = status.get("gate")
        if not isinstance(gate, dict) or gate.get("step_id") != gate_step_id:
            raise SpecKitError("Spec Kit approval gate does not match")
        self._gate_definition(cwd, run_id, gate_step_id)
        payload = self._invoke(
            cwd,
            "workflow",
            "resume",
            run_id,
            "--input",
            f"{input_name}={decision}",
            "--json",
        )
        return self._result(cwd, payload)

    def _result(self, cwd: Path, payload: dict[str, object]) -> SpecKitResult:
        run_id = payload.get("run_id")
        status = payload.get("status")
        step_id = payload.get("current_step_id", "")
        workflow_id = payload.get("workflow_id", "speckit")
        if (
            not isinstance(run_id, str)
            or not _ID.fullmatch(run_id)
            or workflow_id != "speckit"
            or status not in ("created", "running", "completed", "paused", "failed", "aborted")
            or not isinstance(step_id, str)
            or step_id
            and not _STEP.fullmatch(step_id)
        ):
            raise SpecKitError("Spec Kit returned an unsupported workflow result")
        state = {
            "created": "running",
            "running": "running",
            "completed": "completed",
            "paused": "waiting_approval",
            "failed": "failed",
            "aborted": "failed",
        }[status]
        approval = None
        if state == "waiting_approval":
            status_payload = self._invoke(cwd, "workflow", "status", run_id, "--json")
            gate = status_payload.get("gate")
            if status_payload.get("run_id") != run_id or not isinstance(gate, dict):
                raise SpecKitError("Spec Kit approval gate is unavailable")
            gate_id = gate.get("step_id")
            if not isinstance(gate_id, str) or gate_id not in _GATE_INPUTS:
                raise SpecKitError("Spec Kit returned an unsupported approval gate")
            approval = self._gate_definition(cwd, run_id, gate_id)
            step_id = gate_id
        return SpecKitResult(run_id=run_id, state=state, current_step=step_id, approval=approval)

    def _gate_definition(self, cwd: Path, run_id: str, gate_step_id: str) -> ApprovalGate:
        payload = self._invoke(cwd, "workflow", "definition", run_id, "--json")
        if payload.get("run_id") != run_id:
            raise SpecKitError("Spec Kit workflow definition does not match")
        definition = payload.get("definition")
        if not isinstance(definition, dict):
            raise SpecKitError("Spec Kit workflow definition is unavailable")
        workflow = definition.get("workflow")
        steps = definition.get("steps")
        if (
            not isinstance(workflow, dict)
            or workflow.get("id") != "speckit"
            or not isinstance(steps, list)
        ):
            raise SpecKitError("Spec Kit workflow definition is unsupported")
        for step in steps:
            if isinstance(step, dict) and step.get("id") == gate_step_id:
                message = step.get("message")
                if (
                    step.get("type") != "gate"
                    or not isinstance(message, str)
                    or not message.strip()
                ):
                    break
                return ApprovalGate(gate_step_id, message[:1024])
        raise SpecKitError("Spec Kit approval gate is not declared by the workflow")

    def _invoke(self, cwd: Path, *args: str) -> dict[str, object]:
        try:
            output = self.runner.run(
                [self.cli, *args],
                cwd=cwd,
                env=self._environment(cwd),
                timeout_seconds=self.timeout_seconds,
            )
            if not isinstance(output, bytes) or not 1 <= len(output) <= _MAX_STDOUT_BYTES:
                raise ValueError
            payload = json.loads(output.decode("utf-8", "strict"))
        except SpecKitError:
            raise
        except Exception as exc:
            raise SpecKitError("Spec Kit workflow returned invalid data") from exc
        if not isinstance(payload, dict):
            raise SpecKitError("Spec Kit workflow returned invalid data")
        return payload

    def _environment(self, cwd: Path) -> dict[str, str]:
        # Do not inherit user CLI credentials, tokens, proxy variables, or
        # process configuration implicitly. Approved integration credentials
        # must be supplied through trusted runtime configuration.
        env = {
            "PATH": "/usr/local/bin:/usr/bin:/bin",
            "HOME": str(cwd),
            "TMPDIR": str(cwd / ".tmp"),
            "SPECIFY_INIT_DIR": str(cwd),
        }
        env.update(self.runtime_env)
        return env

    @staticmethod
    def _workspace(workspace: Path) -> Path:
        try:
            if not isinstance(workspace, Path) or workspace.is_symlink():
                raise ValueError
            cwd = workspace.resolve(strict=True)
            if not cwd.is_dir():
                raise ValueError
            return cwd
        except (OSError, ValueError) as exc:
            raise ValueError("invalid Spec Kit workspace") from exc
