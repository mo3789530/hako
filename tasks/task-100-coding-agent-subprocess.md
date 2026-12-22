# Task 100 — Coding Agent Subprocess

着手中。[設計](../docs/coding-agent-platform.md#選択式の開発サブプロセス次期設計)。AgentCore の実環境検証は Task 90・96・99 の受け入れ条件に従う。

1. [x] Domain、DSQL Run 作成・読出し、Resource Plane 仕様 API v5 に Subprocess type/version を追加し、Direct を既定値にした。未対応値は拒否し、Direct の既存冪等性 fingerprint を維持する。`/hako implement --subprocess direct|speckit` を Run へ保存する入口も追加。GitHub Actions と正式な Web Run 作成 endpoint は項目 10 を参照。Web の選択・設定プレビューは Task 101 に実装。
2. [x] バージョン付き Subprocess Interface と Registry、ProcessResult の artifact・approval 項目を追加する。
3. [x] AgentCore Worker から Registry と Direct Adapter を呼び、既存 Runtime を実行する経路を追加。ProcessResult の起動状態を検証し、failed/waiting/completed/unknown/adapter error を固定 error code の terminal Workload result に写像して Runtime を呼ばない。Direct の成功結果は既存 `AgentCoreWorkloadResult` に集約。失敗詳細・Approval の本文は公開しない。Python Runtime テスト 8 件、Worker 成功・未対応 Spec Kit・各起動状態のテストが通過。Spec Kit状態/承認のローカルRuntime・API・UI経路は項目7〜11に実装済み。実行有効化はstaging受け入れ待ち。
4. [x] CheckpointStore と検証可能な manifest を定義し、形式・実行識別子・コミット・アーカイブ digest を検証する。
5. [x] Filesystem と S3 の保存・復元・削除を実装し、マニフェストとアーカイブを検証する。
6. [x] 後方互換 migration と DSQL lease claim、Run revision・最新 attempt・lease 所有者を照合する参照更新、同一 transaction の Outbox 登録を追加。`CheckpointAdopter` がS3/Filesystem保存後にrefを検証してDSQL transactionで採用する順序を固定。migration、lease排他、wrong-owner拒否、Outbox原子性、stale revision拒否を含むPostgreSQL統合テストを追加。2026-11-29にローカルPostgreSQLで`TestCheckpointLeaseAndAdoptionAreFencedAndAtomic`を実行して通過。RuntimeからCheckpoint archiveを受け取るWorker接続と未参照Object Cleanupは項目9の復元契約が成立した後に追加。
7. [x contract / local adapter] Specify CLIの固定`workflow run/status/definition/resume --json`契約に合わせたAdapterを実装。固定`speckit` workflowと信頼済み`claude|codex` Integrationだけをargvで呼び、承認は既知gate・Hako決定・現在pausedの照合後にだけresumeする。Fake runnerの5テスト、CLI 1.4.5でpaused run directoryを別workspaceへ複製してresumeするPoC、実Codex CLIへdispatchしてapproval gateで停止するopt-in PoCが通過（2026-11-29）。CLI 0.15.1はdefinition commandがなくfail-closedとなることも確認。Adapter契約とローカルAgent integrationは成立。AgentCore Runtimeへの組込み、Invocation Request/Resultでの状態・archive受け渡し、fenced checkpoint handoff、AWS受入は項目8〜10に残る。[Adapter contract](../docs/coding-agent-speckit-adapter.md)、[Spec Kit workflow CLI](https://github.github.com/spec-kit/workflows/cli.html)、[Integration API](https://github.github.com/spec-kit/integrations/api.html)。
8. [in progress; local Runtime handoff remains] Local Spec Kit→Codex dispatch PoCは通過。Workload state machineに`waiting_approval`非終端状態を追加し、Spec Kit Agent限定で`running → waiting_approval → queued → provisioning`を許可。Owner/Admin承認APIはsnapshot revisionを照合し、decision idempotencyとRun transition/標準Scheduler Outboxを同一transactionで記録する。承認対象Snapshotと同じAttempt/GenerationのCheckpointが採用済みの場合だけ決定を受け付ける。PausedProcessCheckpointAdopterと`AdoptPausedProcess`はCheckpoint/Snapshotのimmutable保存・digest検査後、同じAttempt/Generation・lease・revisionをfenceして両refを採用し、Runを`waiting_approval`へ移す。統合テストはlocal PostgreSQLで通過。migration、Quota保持、timestamp、通常Job拒否、Checkpointなし拒否、承認/再送/競合、標準schedule envelopeもPostgreSQL統合テストで確認。Worker preflightはfrozen Run仕様とInvocationのSubprocess type/version/configを照合し、Direct専用wire contractで表現できないSpec Kitや不一致をAdapter起動前に拒否する。単体/race test通過。

   次の実装単位:
   - [x] 8.1 Go/Python双方にAgentCore Subprocess protocol v2を追加。start/resume request、approve/reject revision、previous-attempt Checkpoint manifest/archive、attempt-bound waiting/completed/failed Snapshot responseをstrict validationし、archive 8 MiB・snapshot 1 MiB・response 12 MiBで上限設定。Checkpoint manifestをschema v2へ上げ、commitとsource digestの両方へCheckpointを固定。Direct proposal v1は変更せず維持。共通JSON fixtureのGo/Python受け入れ、digest・Attempt・generation・approval validation testsを追加。
   - [x] 8.2 AgentCore Runtime内でSpec Kit workflowをstart/resumeし、paused/completed状態と復元用archiveを返す。resume入力はHakoで承認済みのdecisionに限る。HTTP Runtimeに固定Adapter設定を追加し、start時に検証済みsourceを新Workspaceへmaterialize、resume時にdigest/manifest検証済みCheckpointを新Workspaceへ復元する。paused状態はattempt-bound SnapshotとCheckpoint archiveをprotocol v2で返し、terminal状態はarchiveを返さない。Fake Runnerでstart→waiting_approval→別Workspaceへの復元→Hako decisionによるresume→completedを検証。未設定時は拒否し、設定はdefault-off。Python 100 tests passed（2 opt-in skipped）、ruff/mypy passed。
   - [x locally] protocol v2のpaused resultをCheckpoint/Snapshot Storeへ保存し、archiveを含まない`SubprocessHandoff`（attempt pins、manifest、snapshot、immutable refs）を作る`PersistPausedSubprocessResult`を追加。SnapshotにSpec Kitの`workflow_run_id`も永続化し、Web projectionには漏らさない。Control Plane側の`AdoptHandoff`はSnapshotをStoreから読み直し、CheckpointをStore経由で復元してdigest/identityを検証した後、revision/attempt/lease-fenced DSQL adoptionへ渡す。HMACで保護したControl Plane handoff endpointとResource Plane publisher clientも追加し、構造チェック、参照整合性、署名、stale Run拒否を実装。Workerはpause時にimmutable object保存後、小さなrefだけをjournalへ記録してからhandoffを送る。曖昧な応答はrefから再送し、adopt済みの同一refは冪等に受理する。adoption確認後にRuntimeを停止し、通常のWorkload結果を重複publishしない。Worker/APIの環境変数からS3 Storeと専用Secretを接続し、Terraformに専用IAM、環境変数、署名付きAPIルートを追加。race/unit testsと`go test ./...`を通過。AWS実行受け入れは8.5。
   - [x locally] `workflow_run_id`をimmutable snapshotに保持し、Control Plane Brokerから得たapproval/checkpoint metadataを新Attemptのresume requestへ結び付ける`BuildSubprocessResumeRequest`と`SubprocessResumeBroker`境界、DSQL上のRun状態・採用済み参照・decisionを照合する`DSQLSubprocessResumeBroker`を追加。CheckpointStore manifest readerとWorkerのresume broker interfaceを接続し、generation 2以降はbroker materialを検証できなければRuntimeを呼ばず失敗させる。HMAC署名付きResource Plane resume endpointとHTTPS client、S3/Secret設定、Terraform経路を実装。ローカル PostgreSQL で最新Attempt ID・世代・Resource Plane・トークン、decision、保存参照を検証し、broker統合テストを通過。
   - [blocked] 8.5 実AgentCore/IAM/実行隔離のstaging受け入れ。接続先と検証用のAWS認証情報が必要。

   8.1–8.4はfake Runtime・local PostgreSQLで実装/検証可能。Spec Kit capabilityはmanaged-runtime staging受け入れまでdefault-offを維持する。
9. [x locally] CheckpointStoreの再起動後復元で`.specify/workflows/runs/<run_id>/state.json`を保持し、Python Runtime向けに決定的なtar.zst生成・digest検証付き安全復元を実装。`.specify`を含む隠しファイルとexecutable bitを保持し、`.git`/一時ファイルを除外、symlink・special file・path traversal・件数/bytes超過を拒否する。AgentCore Workerはpause時にCheckpoint/Snapshotをimmutable storeへ保存し、journalにrefを記録してControl Planeへhandoffする。新Attemptは承認済みdecisionとfenced CheckpointをBrokerから取得してresume requestへ接続し、再開結果は通常のterminal result経路へ戻す。Go/Python protocol、Worker、HTTP/DSQL broker、Control Plane adoptionにfocused testsとPostgreSQL integration testsがある。Specify CLI 1.4.5のpaused Workflowを別Workspaceへ復元してresumeするPoCも通過（2026-11-29）。実AgentCore/IAM/隔離のstaging受け入れは項目8.5に残る。
10. [partial / blocked] Issue command の Direct/Spec Kit 選択は実装済み。Task 101 から利用する Owner/Admin 向け Direct Run 作成 endpoint と Web 起点 task 保存・認可・冪等性を実装した（2026-11-29）。Spec Kit承認Decision APIはsnapshot revision検証、冪等記録、標準Scheduler Outbox登録まで実装し、Runtime resumeもローカル接続済み。GitHub Actions reusable Action は未実装。この repository に既存 reusable Action や GitHub OIDC を Hako Run 作成権限へ結び付ける認証契約がなく、安全な認証方式を定義する必要がある。
11. [x locally] Task 101 の `frontend/` に Runtime・Coding Agent・Subprocess の選択 UI と Spec Kit 工程のプレビューを実装。既存 Workload 一覧・詳細・Kanban と統合。FE-06でサーバーが許可したDirect構成のRun作成まで接続。FE-07でSubprocess進捗読み取りとOwner/Admin承認・却下UI/APIにも接続済み。Spec Kit実Workflowの状態生成とCheckpointを使った再開はローカルRuntime handoffに接続済み。managed-runtime staging受け入れまで実行Capabilityはdefault-off。

### Subprocess の起動設定

Worker と API は同じ S3 バケット、プレフィックス、KMS キーを設定する。
Worker は `HAKO_AGENTCORE_SUBPROCESS_BUCKET`、`HAKO_AGENTCORE_SUBPROCESS_PREFIX`、
`HAKO_AGENTCORE_SUBPROCESS_KMS_KEY_ID` を読み、API は同名の `HAKO_SUBPROCESS_*` 設定を読む。
Worker の `HAKO_AGENTCORE_SUBPROCESS_URL` は Control Plane の HTTPS オリジン。
Worker の `HAKO_AGENTCORE_SUBPROCESS_SECRET_ARN` は、API の
`HAKO_RESOURCE_PLANE_SUBPROCESS_SECRET_ARNS` で当該 Resource Plane に割り当てた
Secret と同じ鍵を参照する。設定を省略すると既定で無効となる。

Terraform では Control Plane の `subprocess_storage` と Resource Plane の
`agentcore_worker_deployment.subprocess` を設定する。モジュールの構成検証と
モックテストは通過済み。ステージングではバケットと必要な KMS キーのポリシー、
署名付きルートへの到達、チェックポイント応答サイズを含む再開の動作を確認する。
