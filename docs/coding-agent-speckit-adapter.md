# Spec Kit Subprocess Adapter Contract

Status: The adapter, local Runtime start/resume path, and protocol v2 wire
types are implemented. Resource Plane checkpoint adoption, Control Plane
reference publication, new-attempt resume composition, and live AWS acceptance
remain follow-up work tracked by Tasks 100 and 102.

The Runtime requires an explicitly configured absolute `specify` executable
and fixed workflow configuration; it is disabled by default. The current
AgentCore image does not install Specify CLI. Older CLI versions may expose
`workflow status` but not the persisted `workflow definition` command required
to validate approval gates; for example, 0.15.1 fails closed in the local
compatibility check.

## Ownership

- Hako selects the fixed `speckit` workflow and a deployment-approved Agent
  integration (`claude` or `codex`). Request data cannot select an executable,
  workflow file, integration, or extra CLI argument.
- Specify owns internal stage progression and its workflow run state. Hako
  reads `workflow status --json` and the persisted `workflow definition --json`
  to project the current step and an explicitly supported review gate.
- Hako owns Tenant/Run/attempt authorization, Runtime lifecycle, checkpoint
  persistence, approval authorization, and whether a resume may be scheduled.
  The adapter only translates an already authorized decision into a Spec Kit
  verdict input.

## CLI boundary

The local adapter is `coding-agent/src/hako_coding_agent/speckit.py`. It uses an
argv-based runner with `shell=False`, a deployment-pinned absolute `specify`
path, a fixed `speckit` workflow ID, bounded task/result sizes, a timeout, and a
small environment assembled from trusted runtime configuration. It discards
CLI stderr and maps all command failures to a fixed error, so prompts, model
output, paths, and provider details are not returned as API errors.

Start:

```text
specify workflow run speckit --json \
  --input integration=<trusted claude|codex> \
  --input spec=<task>
```

For a paused workflow, the adapter reads status and the run's frozen definition.
Only declared `review-spec` and `review-plan` gate steps are projected. Resume
requires the same current paused gate and an Hako-authorized `approve` or
`reject` decision:

```text
specify workflow resume <run_id> \
  --input speckit_review_spec_verdict=<approve|reject> --json
```

The plan gate uses `speckit_review_plan_verdict`. Hako must bind each decision
to the Tenant, Run, attempt, snapshot revision, gate, and approver before it
calls resume. Unknown gates, mismatched run IDs, unsupported workflow
definitions, and stale/non-paused runs fail closed.

## Persistent state and next integration seam

The CLI run directory and generated Spec Kit files live in the attempt's
ephemeral workspace. `coding-agent/src/hako_coding_agent/checkpoint.py` now
creates deterministic zstd-compressed tar archives and safely restores them,
including hidden `.specify` workflow state. It excludes `.git` and temp files,
and rejects symlinks, special files, traversal paths, duplicate entries, and
size/count overflow. Invocation and Worker wiring must still bind the archive
to the original commit/source digest, Tenant/Run/attempt, adapter and workflow
versions before invoking `workflow resume`. The CLI's `run_id` is subprocess
metadata, not an authorization token.

The Runtime can now return a protocol v2 waiting result and checkpoint archive,
and accept a validated prior-attempt checkpoint plus Hako approval on resume.
The remaining handoff is in the Resource Plane Worker: persist the archive and
snapshot through the immutable Checkpoint/Snapshot stores, send metadata-only
references to the Control Plane, and adopt them under the current DSQL
revision/attempt lease before exposing `waiting_approval`. Resume must resolve
the approved references for a new attempt and invoke the Runtime with the
restored checkpoint. Until that worker/API composition is complete, the API
does not advertise Spec Kit as runnable.

## Verification

Unit tests use a fake runner to assert the exact argv, environment boundary,
workflow/gate validation, and approval mapping. A disposable-workspace PoC
exercises `run/status/definition/resume` and copies a paused run directory to a
fresh workspace path before resuming. It confirms the CLI's persisted files are
sufficient across a workspace relocation. Protocol v2 Runtime tests also
restore a verified Hako checkpoint into a fresh workspace and resume after an
Hako decision; they do not verify Resource Plane persistence/adoption or a
cross-Runtime AWS deployment. An additional
opt-in PoC initializes a disposable git repository, dispatches the bundled
`speckit` workflow through a configured Codex CLI, and confirms it reaches the
Hako approval gate. Enable it with `HAKO_SPECIFY_LIVE_INTEGRATION=1`,
`HAKO_SPECIFY_CLI=/absolute/path/to/specify`, and
`HAKO_CODEX_HOME=/absolute/path/to/codex-auth`. This invokes the configured
Codex service but does not use AWS or publish repository changes. AgentCore
composition and Hako checkpoint archive adoption are still required before
enabling the combination in capabilities or deploying the image.

The command and status shape follows the [Specify Workflow CLI reference](https://github.github.com/spec-kit/workflows/cli.html),
the [Workflow overview](https://github.com/github/spec-kit/blob/main/docs/workflows/overview.md),
and the [Integration API reference](https://github.github.com/spec-kit/integrations/api.html).
