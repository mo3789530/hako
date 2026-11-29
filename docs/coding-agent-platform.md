# Hako Coding Agent Platform

Repository isolation design and its current implementation status are documented
in [Coding Agent repository isolation](agent-repository-isolation.md).

Status: design and local prototype. AgentCore execution and production
activation are not implemented. This document describes the initial coding
agent milestone, not a claim that a general agent platform is operational.
The implementation backlog and acceptance criteria are in [Tasks 90–96](../tasks/README.md).

## Goal and boundaries

Hako accepts an authorized coding task for a Tenant and Repository at an
immutable commit, runs an agent in an isolated attempt, and presents a change
proposal and verification evidence. Hako independently verifies the exact
proposal before its Broker may create a policy-approved branch or PR. Human
review remains required; this path does not merge or deploy.

The selected initial execution backend is **Amazon Bedrock AgentCore Runtime**;
HakoCodingAgent is implemented in Python. Hako retains its existing Workload
Run, authorization, artifact, verifier and Broker responsibilities. AgentCore
sessions execute untrusted repository work and do not gain GitHub write tokens.
An Agent's reported success or local test result is not publication evidence.

```text
authorized task + pinned commit
  -> Hako Run / attempt -> AgentCore session -> Python coding agent
  -> bounded change proposal -> independent verifier -> Hako Broker -> PR
                                     ^                  |
                            exact proposal digest    cleanup confirmed
```

All production execution is default-off until lifecycle, effective isolation,
credentials, egress and cleanup are verified on the target AWS environment.

## Managed runtime routing

The initial AgentCore placement and security decision is documented in the
[AgentCore Runtime placement ADR](agentcore-runtime-placement.md).
The supported Python harness and trusted model policy are documented in the
[coding-agent harness policy](coding-agent-harness-policy.md).
The versioned source and proposal boundaries are in the
[coding-agent source/proposal contract](coding-agent-source-proposal-contract.md).
Independent checks and the initial Terraform boundary are defined in the
[coding-agent verification policy](coding-agent-verification-policy.md).
The AgentCore threat model and credential/egress acceptance gates are in the
[isolation and credentials baseline](coding-agent-isolation-and-credentials.md).


| Hako workload | Execution target |
| --- | --- |
| Automated Coding Agent Run | Amazon Bedrock AgentCore Runtime, with one session per Run attempt |
| GitHub Actions jobs | Hako ephemeral GitHub Actions runner on Lambda MicroVM |
| Interactive Workspace for VS Code | Workspace Agent on Lambda MicroVM, with browser and Remote SSH access through the Gateway |

For this deployment, route automated coding attempts explicitly to AgentCore
and surface a configuration or provider error when that route is unavailable.
The existing Native Agent paths remain available for local development tests.
Task 98 tracks a separate local Workspace deployment.

The independent verifier must bind its result to the exact proposal digest.
For the managed deployment, evaluate running that verification as a trusted
GitHub Actions job on the ephemeral runner. The existing Task 89 verifier is
the local reference for the publication gate. Keep publication disabled in
the new route until verifier provenance, digest binding, and cleanup are
verified.

## Current implementation

- Workload Run state, task identity, source checkout and proposal verification
  primitives exist in Hako; the Task 89 Broker publication route is locally
  implemented with fake-provider and database tests. Deployment and actual AWS
  and GitHub execution remain open. See [Workload Runs](software-factory-workloads.md)
  and [Task 89](../tasks/task-89-agent-proposal-publishing.md).
- The Python [coding-agent](../coding-agent/README.md) prototype has a bounded
  plan/code/verify/review workflow, an in-memory workspace, source TAR digest
  validation, a Bedrock Converse adapter and an `agent_changes` ZIP encoder.
  Tests use synthetic model/verifier adapters; source/ZIP format interoperability
  has been checked with Go. No live Bedrock request has been validated.
- AgentCore session identity and initial journal preparation primitives exist,
  but are not wired to dispatch, AWS invocation or cleanup. The Python Agent has
  no AgentCore entrypoint or production source/verifier/result adapters.
- Python, Java, Go, Rust, TypeScript and Terraform are detected as advisory model
  context. This does not provide their toolchains or prove tests ran. Protected
  `infra/` and `terraform/` paths remain unavailable to proposal generation;
  Terraform plan/apply is not implemented.
- The source loader holds supported source in memory. Protected paths are hidden
  from model tools, binary files cannot be read as text and executable files
  cannot be changed. Symlinks, oversized files, deletions and mode changes are
  not supported. These constraints exclude some normal repositories.

## Decisions still required

| Area | Decision or work needed | Task |
| --- | --- | --- |
| Runtime and workspace | Runtime tenancy, Lambda MicroVM support, workspace path/capacity, persistence, restart and cleanup evidence | [91](../tasks/task-91-agent-runtime-and-workspace.md) |
| Harness and model | Harness contract, optional Claude/Codex adapters, approved models/regions, budgets and tool controls | [92](../tasks/task-92-coding-agent-harness-model.md) |
| Source and proposal | Attempt-authorized delivery, supported source types, deletion/rename/mode representation and digest binding | [93](../tasks/task-93-agent-source-proposal-contract.md) |
| Language verification | Explicit toolchains, dependencies and isolated checks for each language and mixed repositories | [94](../tasks/task-94-coding-agent-verification-terraform.md) |
| Terraform | Scoped path authorization across all validation/publication boundaries; separate decisions for fmt, validate and credentialed plan | [94](../tasks/task-94-coding-agent-verification-terraform.md) |
| Isolation and credentials | Runtime IAM, brokered access, effective repository-process credential and egress isolation | [95](../tasks/task-95-agent-isolation-and-credentials.md) |
| Lifecycle and operations | Fenced invocation, cancellation, recovery, cleanup, progress, quotas, logs, deployment and teardown | [96](../tasks/task-96-agentcore-lifecycle-operations.md) |

The initial workspace recommendation is a per-attempt temporary filesystem,
deleted after execution and confirmed cleanup, with the pinned commit and Hako
artifacts as the durable sources of truth. This is a proposal: concrete paths,
storage, persistence and behavior for each backend are not yet selected.
AgentCore session stop alone must not be assumed to prevent a later invocation
from restarting that session; the Hako terminal fence and in-flight operations
must also be reconciled.

Additional harnesses are optional and not implemented. Any adapter must obey
the same task identity, tool authorization, cancellation, bounded output,
cleanup and independently verified publication contracts. AgentCore Runtime
and Lambda MicroVM are execution backends; harness and model selection are
separate choices. Lambda MicroVM support for this Python agent is undecided.

## Milestones

1. **Local contracts:** decide runtime/workspace, source and proposal contracts,
   verification profiles and credential boundaries; implement fake-provider
   lifecycle tests and explicit failure/cleanup behavior.
2. **One repository E2E:** in a disposable AWS environment, run one authorized
   Tenant/Repository task at a pinned commit through AgentCore, independently
   verify the exact proposal, create an approved PR through the Broker and
   confirm session and workspace cleanup. Record real AWS/GitHub evidence.
3. **Operational platform:** add policy administration, model/harness selection,
   usage and cost reporting, audit, progress and logs, quotas, alarms and
   recovery. Expand language/toolchain support and optional runtime/harness
   adapters only after their enforcement and lifecycle are tested.

Task 90 is complete only when its [acceptance criteria](../tasks/task-90-agentcore-coding-agent.md)
are met. A synthetic test or a locally generated ZIP is not an AWS E2E result.

## 選択式の開発サブプロセス（次期設計）

Subprocess は Coding Agent が使う開発手順を表す。Run 作成時に
Runtime、Agent、Subprocess、Storage を独立して解決し、選択とバージョンを
Run の実行仕様に固定する。既存の Python/Bedrock harness も Direct で利用する。

| 概念 | 設計上の選択肢 | 初期導入 |
| --- | --- | --- |
| Runtime | AgentCore、Lambda MicroVM | AgentCore を先に検証 |
| Agent | 既存 Python harness、Claude Code、Codex | 既存 harness を維持し、追加 Adapter を個別検証 |
| Subprocess | Direct、Spec Kit、Custom | 省略時は Direct。Custom は将来拡張 |
| Storage | S3、Filesystem、テスト用 Memory | AWS は S3、ローカルは Filesystem |

組み合わせの受付は Runtime の能力（ファイル復元、実行予算、ツール環境）、
Agent Adapter の能力、テナントポリシーを照合して決める。Spec Kit は通常の
Runtime Provider 上で動かす。対応を確認した組み合わせから有効にし、再開時は
固定済みの実行仕様で再検証する。

### Go の境界

既存の `internal/domain`、`internal/store/workloads`、
`internal/workloadjobs`、`internal/workloadagentcore` を起点とする。
新規の Subprocess Registry は type と version で Adapter を解決する。
Checkpoint 契約には実行基盤の型を持ち込まず、S3 と Filesystem は共通の
保存・復元契約を実装する。AgentCore 内の Adapter 呼び出しはバージョン付き
リクエストと結果で接続する。

```go
type SubprocessSpec struct {
    Type    string
    Version string
    Config  json.RawMessage
}

type Subprocess interface {
    Name() string
    Start(context.Context, ProcessRequest) (ProcessResult, error)
    Resume(context.Context, ResumeRequest) (ProcessResult, error)
}

type CheckpointStore interface {
    Save(context.Context, SaveCheckpointRequest) (CheckpointRef, error)
    Restore(context.Context, CheckpointRef, string) error
    Delete(context.Context, CheckpointRef) error
}
```

ProcessRequest は認可済みの Run/attempt、固定コミット、作業ディレクトリ、
実行予算を受け取る。ResumeRequest は採用済み Checkpoint と承認対象を追加する。
ProcessResult は状態（running、waiting_approval、completed、failed）、表示用の
工程、Checkpoint と成果物参照、任意の承認要求、エラーコードを返す。
Run のオーケストレーターが外部ライフサイクルと各 Adapter を管理し、
Spec Kit が Specify → Clarify → Plan → Tasks → Implement の内部進行を担う。
工程表示は Adapter の報告を使い、承認と公開の条件は Hako が判定する。

### Run と保存先

- **DSQL** は既存の Workload Run を再利用する。Coding Agent 用の実行仕様に
  subprocess type/version を追加し、Run に最新 Checkpoint の参照と保留中の
  承認対象を関連づける。既存 Run の読み取りでは未指定を Direct として解決する。
  排他には既存の Run revision と試行の識別子・リースを使う。
- **S3** は Run 単位で入力、Subprocess の内部状態、仕様書や計画、復元可能な
  セッションデータ、作業差分、Checkpoint、結果を保持する。実行ログは
  S3 または CloudWatch に保存する。Spec Kit 固有の状態は
  `subprocess/speckit/` 配下に置く。
- **GitHub** はリポジトリとレビューを担う。固定コミットと最終提案のダイジェストを
  既存の独立 Verifier と Broker に渡し、公開認可を適用する。
- **Runtime** は固定コミットと Checkpoint をローカル作業領域に展開する。
  復元の契約は manifest に明示したファイルとワークフロー状態で構成する。
  エージェント固有のセッション復元は Adapter ごとに検証する。

```text
tenants/<tenant_id>/runs/<run_id>/
  input/{task.json,context.json}
  subprocess/<type>/{manifest.json,state/,artifacts/}
  checkpoints/<generation>/{manifest.json,checkpoint.tar.zst}
  logs/
  output/{agent_changes.zip,result.json}
```

世代キーは並行試行でも衝突しない ID とし、各オブジェクトは条件付き作成で
固定する。Manifest は形式バージョン、Tenant/Run/attempt、元の revision、
固定コミット、Adapter バージョン、アーカイブのサイズと SHA-256、
成果物の参照とダイジェストを記録する。採用した参照は manifest の
ダイジェストに結び付ける。復元は新規ディレクトリを使い、ダイジェスト、
展開上限、パス逸脱、リンク、重複エントリを検査する。短期 URL または
Storage Broker は試行に認可されたオブジェクトと操作に限定する。

### Checkpoint の採用と承認

1. Runtime は新世代をアップロードする。Hako は manifest、ダイジェスト、
   Run/attempt への帰属を確認する。
2. Hako は単一の DSQL トランザクションで revision、現在の attempt とリース、
   許可された状態遷移を照合する。最新 Checkpoint 参照、Run 状態、必要な承認対象を
   更新し、Outbox イベントを記録する。
3. 承認待ちでは現在の Runtime を終了する。GitHub の承認イベントは署名と
   delivery の重複を検査し、対象リポジトリ、承認者の権限、待機中の revision、
   Checkpoint と提示した成果物のダイジェストを照合する。承認記録と再開の
   Outbox 登録を同一トランザクションで行う。
4. 再開の dispatch は前 attempt の終了を確認し、新 attempt を採番して採用済み
   Checkpoint を復元する。重複イベントは同じ状態遷移を再適用しない。
   キャンセルで revision を進め、遅れて届いた保存や承認を失効させる。

外部状態は、キュー → 実行環境の準備 → 実行 → Checkpoint 保存 →
承認待ちまたは検証 → 完了を基本とする。承認後は実行環境の準備に戻る。
失敗とキャンセルは既存の Run 終了処理に接続する。アップロード後に採用されなかった
世代は猶予期間後に回収する。回収前に Run・保留中の承認・復元中の試行からの参照を
確認し、採用処理と競合しないよう期限切れの試行に回収対象を限定する。

### 利用者の入口

GitHub Actions の入力と Issue コマンドには共通の `subprocess` 選択を追加する。
`subprocess: speckit` または `/hako implement --subprocess speckit` で選び、
省略時は Direct とする。両方とも同じ Run 作成時の認可と能力検証を通す。

Web UI の設計モックでは Repository、Task、Runtime、Agent、Subprocess、
Storage を選択し、設定をコピーできる。工程プレビューは Direct と Spec Kit の
選択に追従する。Spec Kit の初期ゲート候補は Specify 後と Tasks 後とし、
ゲートの要否は Hako のポリシーで決める。モックの操作範囲は設定生成までとする。

### 実装順と受け入れ条件

1. Agent 実行仕様への Subprocess 追加、Registry、Direct の順で導入する。
   既存リクエストと保存済み Run が従来の実行経路で動くことを確認する。
2. CheckpointStore、Filesystem と S3、revision と attempt の照合を実装する。
   並行保存、リース失効、アップロード後の DB 障害、キャンセル競合を検証する。
3. Spec Kit Adapter を AgentCore 上で実行する。Runtime を終了して別セッションで
   復元し、固定コミット、工程位置、成果物、差分が一致することを確認する。
   異なる Runtime への復元は別の PoC で可搬性を確認してから有効化する。
4. GitHub の承認・再開をつなぎ、古い承認と重複 delivery が再開を起こさないこと、
   最終提案が既存の検証と公開認可を通ることを確認する。
5. Web UI の選択・工程プレビュー・設定コピーを追加する。Run API を接続した
   段階で、実行可否と承認状態をサーバー側の判定に基づいて表示する。
