# GitHub Actions Coding Agent

Hako provides a reusable workflow at
`.github/workflows/coding-agent.yml`. It creates one Hako Coding Agent Run
from a `workflow_dispatch` job without a long-lived Hako credential.

## Caller workflow

Pin the Hako reusable workflow to a reviewed commit SHA. The caller workflow
must grant `id-token: write`; the called workflow requests an OIDC token with
the fixed audience `hako.coding-agent.run`. GitHub includes `job_workflow_ref`
for jobs using reusable workflows, which lets Hako verify the called workflow
identity directly ([OIDC claim reference](https://docs.github.com/en/actions/reference/security/oidc),
[OIDC with reusable workflows](https://docs.github.com/en/actions/how-tos/secure-your-work/security-harden-deployments/oidc-with-reusable-workflows)).

```yaml
name: Ask Hako Coding Agent
on:
  workflow_dispatch:
    inputs:
      task:
        description: Work for the Coding Agent
        required: true
        type: string

permissions:
  id-token: write

jobs:
  hako:
    uses: mo3789530/hako/.github/workflows/coding-agent.yml@<reviewed-40-character-commit-sha>
    with:
      api_url: https://hako.example.com
      tenant_id: tenant_example
      installation_id: "12345678"
      task: ${{ inputs.task }}
```

The reusable workflow returns `jobs.hako.outputs.run_id`. It only submits a
task; it does not check out or modify the caller repository.

## Hako configuration

The Control Plane route is disabled by default. Enable it only after the
Workload scheduler, AgentCore Worker/Runtime, GitHub Broker, and Tenant model
credential path are deployed:

```hcl
enable_outbox_dispatcher                = true
enable_workload_run_creation           = true
enable_coding_agent_run_creation       = true
enable_github_actions_coding_agent     = true
github_actions_coding_agent_workflow_refs = [
  "mo3789530/hako/.github/workflows/coding-agent.yml@<reviewed-40-character-commit-sha>",
]
```

For a local API, set `HAKO_WORKLOAD_RUNS_ENABLED=true`,
`HAKO_CODING_AGENT_RUNS_ENABLED=true`, and
`HAKO_GITHUB_ACTIONS_CODING_AGENT_ENABLED=true`. Set
`HAKO_GITHUB_ACTIONS_CODING_AGENT_WORKFLOW_REFS` to the comma-separated exact
workflow refs. The local caller still needs a self-hosted GitHub runner that
can reach the loopback API.

The workflow refs are exact `job_workflow_ref` values. Hako accepts at most
eight sorted, unique refs; pinning a commit SHA is recommended. API Gateway
limits the public route to five requests per second with a burst of ten.

The Tenant Owner/Admin must also register the GitHub App Installation and
enable Factory and native Agent model access for the repository. The workflow
inputs select a Tenant and Installation, but those values grant no access by
themselves: Hako requires the signed OIDC Repository ID and owner/repository
name to match the active registered repository in that exact Tenant and
Installation. The caller ref must be the repository's configured default
branch.

## Authentication and replay behavior

The API verifies the GitHub issuer and RS256 signature against GitHub's JWKS,
the exact single audience, token times, standard or immutable-ID subject,
`workflow_dispatch` event, caller workflow ref, reusable workflow ref, numeric
Repository/Owner IDs, and SHA. `job_workflow_ref` must match the operator's
exact allowlist. The caller workflow must belong to the token Repository and
run on its configured default branch. The Tenant path and Installation ID are
then checked against the active GitHub App registry, Factory opt-in, approved
integration, and current model access.

Hako derives the commit SHA, Repository ID, run ID, and run attempt from the
verified token. A repository/run/attempt identity is idempotent: an identical
retry returns the existing Run, and a retry with a different task conflicts.
The OIDC token is held in memory for verification and is not written to the
database, logs, response, or Run metadata. The audit record names GitHub
Actions as a system actor rather than attributing it to a Tenant user.

The workflow request may use HTTP only for a loopback Hako API during local
development. Hosted deployments require HTTPS. A self-hosted GitHub runner is
needed to reach a developer's local API.
