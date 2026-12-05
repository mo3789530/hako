import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

from hako_coding_agent.speckit import (
    LocalCommandRunner,
    SpecKitError,
    SpecKitWorkflowAdapter,
)


class FakeRunner:
    def __init__(self, responses):
        self.responses = list(responses)
        self.calls = []

    def run(self, argv, *, cwd, env, timeout_seconds):
        self.calls.append((list(argv), cwd, dict(env), timeout_seconds))
        if not self.responses:
            raise AssertionError("unexpected Spec Kit CLI call")
        return json.dumps(self.responses.pop(0)).encode()


class SpecKitWorkflowAdapterTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.workspace = Path(self.temp.name)

    def tearDown(self):
        self.temp.cleanup()

    @staticmethod
    def paused(run_id="run_123", gate="review-spec"):
        return {
            "run_id": run_id,
            "workflow_id": "speckit",
            "status": "paused",
            "current_step_id": gate,
            "current_step_index": 1,
        }

    @staticmethod
    def gate_status(run_id="run_123", gate="review-spec"):
        return {
            "run_id": run_id,
            "status": "paused",
            "current_step_id": gate,
            "gate": {"step_id": gate},
        }

    @staticmethod
    def definition(run_id="run_123", gate="review-spec"):
        return {
            "run_id": run_id,
            "definition": {
                "workflow": {"id": "speckit"},
                "steps": [
                    {"id": gate, "type": "gate", "message": "Review the specification."},
                ],
            },
        }

    def adapter(self, runner):
        return SpecKitWorkflowAdapter(
            cli="/usr/local/bin/specify", integration="codex", runner=runner
        )

    def test_start_uses_fixed_workflow_and_projects_approval_gate(self):
        runner = FakeRunner([self.paused(), self.gate_status(), self.definition()])
        result = self.adapter(runner).start(self.workspace, "Implement issue #123")

        self.assertEqual(result.run_id, "run_123")
        self.assertEqual(result.state, "waiting_approval")
        self.assertEqual(result.current_step, "review-spec")
        self.assertEqual(result.approval.message, "Review the specification.")
        argv = runner.calls[0][0]
        self.assertEqual(
            argv[:5], ["/usr/local/bin/specify", "workflow", "run", "speckit", "--json"]
        )
        self.assertEqual(
            argv[-4:], ["--input", "integration=codex", "--input", "spec=Implement issue #123"]
        )
        self.assertNotIn("AWS_SECRET_ACCESS_KEY", runner.calls[0][2])
        self.assertEqual(runner.calls[0][2]["HOME"], str(self.workspace))

    def test_resume_requires_matching_paused_gate_and_maps_only_hako_decisions(self):
        complete = {
            "run_id": "run_123",
            "workflow_id": "speckit",
            "status": "completed",
            "current_step_id": "implement",
            "current_step_index": 4,
        }
        runner = FakeRunner([self.gate_status(), self.definition(), complete])
        result = self.adapter(runner).resume(
            self.workspace, "run_123", gate_step_id="review-spec", decision="approve"
        )

        self.assertEqual(result.state, "completed")
        self.assertEqual(
            runner.calls[-1][0],
            [
                "/usr/local/bin/specify",
                "workflow",
                "resume",
                "run_123",
                "--input",
                "speckit_review_spec_verdict=approve",
                "--json",
            ],
        )

    def test_resume_rejects_gate_confusion_and_untrusted_decision(self):
        runner = FakeRunner([self.gate_status(gate="review-plan")])
        with self.assertRaises(SpecKitError):
            self.adapter(runner).resume(
                self.workspace, "run_123", gate_step_id="review-spec", decision="approve"
            )
        self.assertEqual(len(runner.calls), 1)

        with self.assertRaises(ValueError):
            self.adapter(FakeRunner([])).resume(
                self.workspace, "run_123", gate_step_id="review-spec", decision="merge"
            )

    def test_rejects_unknown_workflow_and_malformed_cli_output(self):
        runner = FakeRunner([{"run_id": "run_123", "workflow_id": "custom", "status": "completed"}])
        with self.assertRaises(SpecKitError):
            self.adapter(runner).start(self.workspace, "task")

        runner = FakeRunner([b"not-json"])
        with self.assertRaises(SpecKitError):
            self.adapter(runner).start(self.workspace, "task")

    def test_configuration_and_workspace_are_fail_closed(self):
        for values in (
            {"cli": "specify", "integration": "codex"},
            {"cli": "/usr/local/bin/specify", "integration": "unknown"},
            {"cli": "/usr/local/bin/specify", "integration": "codex", "timeout_seconds": 901},
        ):
            with self.assertRaises(ValueError):
                SpecKitWorkflowAdapter(**values)

        outside = self.workspace / "missing"
        with self.assertRaises(ValueError):
            self.adapter(FakeRunner([])).start(outside, "task")


@unittest.skipUnless(os.environ.get("HAKO_SPECIFY_CLI"), "set HAKO_SPECIFY_CLI to run the CLI PoC")
class SpecKitWorkflowCLITests(unittest.TestCase):
    def test_cli_run_status_definition_and_resume_contract(self):
        cli = Path(os.environ["HAKO_SPECIFY_CLI"])
        if not cli.is_absolute() or not cli.is_file():
            self.fail("HAKO_SPECIFY_CLI must name an absolute CLI executable")
        with tempfile.TemporaryDirectory(prefix="hako-speckit-cli-test-") as temp:
            workspace = Path(temp)
            subprocess.run(
                [
                    str(cli),
                    "init",
                    "--here",
                    "--ignore-agent-tools",
                    "--force",
                    "--integration",
                    "copilot",
                ],
                cwd=workspace,
                check=True,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            workflow = workspace / "workflow.yml"
            workflow.write_text(
                """schema_version: "1.0"
workflow:
  id: speckit
  name: Hako Adapter Smoke
  version: 1.0.0
inputs:
  spec:
    type: string
  integration:
    type: string
  speckit_review_spec_verdict:
    type: string
    default: ""
steps:
  - id: review-spec
    type: gate
    message: Review the specification.
    options: [approve, reject]
    verdict_input: speckit_review_spec_verdict
""",
                encoding="utf-8",
            )
            subprocess.run(
                [str(cli), "workflow", "add", str(workflow), "--dev"],
                cwd=workspace,
                check=True,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            adapter = SpecKitWorkflowAdapter(
                cli=str(cli), integration="codex", runner=LocalCommandRunner(), timeout_seconds=120
            )
            paused = adapter.start(workspace, "Adapter CLI smoke test")
            self.assertEqual(paused.state, "waiting_approval")
            self.assertIsNotNone(paused.approval)
            self.assertEqual(paused.approval.step_id, "review-spec")
            restored_workspace = Path(temp) / "runtime-session-b"
            shutil.copytree(workspace, restored_workspace)
            completed = adapter.resume(
                restored_workspace,
                paused.run_id,
                gate_step_id="review-spec",
                decision="approve",
            )
            self.assertEqual(completed.state, "completed")


@unittest.skipUnless(
    os.environ.get("HAKO_SPECIFY_LIVE_INTEGRATION"),
    "set HAKO_SPECIFY_LIVE_INTEGRATION=1 to run an isolated Codex integration PoC",
)
class SpecKitCodexIntegrationTests(unittest.TestCase):
    def test_real_codex_integration_stops_at_spec_approval_gate(self):
        cli = Path(os.environ["HAKO_SPECIFY_CLI"])
        codex = shutil.which("codex")
        codex_home = os.environ.get("HAKO_CODEX_HOME")
        if not cli.is_absolute() or not cli.is_file() or codex is None:
            self.fail("Specify CLI and Codex CLI must be available")
        if not codex_home or not Path(codex_home).is_absolute():
            self.fail(
                "HAKO_CODEX_HOME must name the explicitly selected Codex credential directory"
            )
        with tempfile.TemporaryDirectory(prefix="hako-speckit-codex-integration-") as temp:
            workspace = Path(temp)
            subprocess.run(
                ["git", "init", "--quiet"],
                cwd=workspace,
                check=True,
                timeout=30,
            )
            subprocess.run(
                [str(cli), "init", "--here", "--force", "--integration", "codex"],
                cwd=workspace,
                check=True,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=120,
            )
            subprocess.run(
                [str(cli), "workflow", "add", "speckit"],
                cwd=workspace,
                check=True,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=120,
            )
            adapter = SpecKitWorkflowAdapter(
                cli=str(cli),
                integration="codex",
                runner=LocalCommandRunner(),
                runtime_env={
                    "PATH": f"{Path(codex).parent}:/usr/local/bin:/usr/bin:/bin",
                    "CODEX_HOME": codex_home,
                },
                timeout_seconds=300,
            )
            result = adapter.start(
                workspace,
                "For this disposable adapter smoke test, add a file named "
                "hako-adapter-smoke.txt containing exactly 'adapter works'.",
            )
            self.assertEqual(result.state, "waiting_approval")
            self.assertEqual(result.current_step, "review-spec")
            self.assertIsNotNone(result.approval)


if __name__ == "__main__":
    unittest.main()
