# Task 100 — Coding Agent Subprocess

着手中。[設計](../docs/coding-agent-platform.md#選択式の開発サブプロセス次期設計)。AgentCore の実環境検証は Task 90・96・99 の受け入れ条件に従う。

1. [x] Domain、DSQL Run 作成・読出し、Resource Plane 仕様 API v5 に Subprocess type/version を追加し、Direct を既定値にした。未対応値は拒否し、Direct の既存冪等性 fingerprint を維持する。`/hako implement --subprocess direct|speckit` を Run へ保存する入口も追加。GitHub Actions と正式な Web Run 作成 endpoint は項目 10 を参照。Web の選択・設定プレビューは Task 101 に実装。
2. [x] バージョン付き Subprocess Interface と Registry、ProcessResult の artifact・approval 項目を追加する。
3. [x] AgentCore Worker から Registry と Direct Adapter を呼び、既存 Runtime を実行する経路を追加。ProcessResult の起動状態を検証し、failed/waiting/completed/unknown/adapter error を固定 error code の terminal Workload result に写像して Runtime を呼ばない。Direct の成功結果は既存 `AgentCoreWorkloadResult` に集約。失敗詳細・Approval の本文は公開しない。Python Runtime テスト 8 件、Worker 成功・未対応 Spec Kit・各起動状態のテストが通過。Spec Kit固有のApproval/Artifacts投影は項目 7・10 の実行契約/API待ち。
4. [x] CheckpointStore と検証可能な manifest を定義し、形式・実行識別子・コミット・アーカイブ digest を検証する。
5. [x] Filesystem と S3 の保存・復元・削除を実装し、マニフェストとアーカイブを検証する。
6. [x] 後方互換 migration と DSQL lease claim、Run revision・最新 attempt・lease 所有者を照合する参照更新、同一 transaction の Outbox 登録を追加。`CheckpointAdopter` がS3/Filesystem保存後にrefを検証してDSQL transactionで採用する順序を固定。migration、lease排他、wrong-owner拒否、Outbox原子性、stale revision拒否を含むPostgreSQL統合テストを追加。2026-11-29の再実行では`HAKO_TEST_DATABASE_URL`未設定のため統合テストはskip（コンパイル確認済み）。RuntimeからCheckpoint archiveを受け取るWorker接続と未参照Object Cleanupは項目9の復元契約が成立した後に追加。
7. [blocked] Specify CLI 1.4.5 のローカルPoCで `workflow status --json` / `definition --json` による工程・gate取得と、paused run の `workflow resume --input ...` を確認。完了済み step が再実行されないことも確認した（2026-11-29、隔離した shell-only workflow）。CLIは状態・定義・resumeの境界を提供するが、現行Python/Bedrock AgentにはSpec Kit command/promptを実行するIntegration CLIがない。AgentCore実行環境で安全に呼び出す固定workflow・Agent adapter・CLIプロセス境界と成果物/checkpointの受渡しが未実装のため blocked を維持する。[Spec Kit workflow CLI](https://github.github.com/spec-kit/workflows/cli.html)、[workflow integration要件](https://github.github.com/spec-kit/workflows/overview.html)。
8. [blocked] 項目 7 の Spec Kit 実行 Adapter が未成立のため、AgentCore 実行と組み合わせ検証は開始できない。対応 Runtime と Coding Agent の Capability 登録後に再開。
9. [blocked] 保存層は再起動後のアーカイブ復元を検証するが、Spec Kit Workflow State を含む Checkpoint 形式と復元先 Runtime の取込処理が未定義。項目 7・8 の実装後に PoC。
10. [partial / blocked] Issue command の Direct/Spec Kit 選択は実装済み。Task 101 から利用する Owner/Admin 向け Direct Run 作成 endpoint と Web 起点 task 保存・認可・冪等性を実装した（2026-11-29）。GitHub Actions reusable Action と Spec Kit 承認・再開 API は未実装。この repository に既存 reusable Action や GitHub OIDC を Hako Run 作成権限へ結び付ける認証契約がなく、安全な認証方式を定義する必要がある。承認 API は項目 7〜9 の Spec Kit Adapter/Checkpoint 状態契約後に再開。
11. [x] Task 101 の `frontend/` に Runtime・Coding Agent・Subprocess の選択 UI と Spec Kit 工程のプレビューを実装。既存 Workload 一覧・詳細・Kanban と統合。Task 101 FE-06 でサーバーが許可した Direct 構成の Run 作成まで接続済み。Spec Kit 進捗・承認の実接続は項目 7〜10 と FE-07 に残る。
