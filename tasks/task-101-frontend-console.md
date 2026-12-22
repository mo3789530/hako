# Task 101 — Hako Web Console

Task 100 の Web UI 実装。初回の対象は Coding Agent の実行一覧・詳細、閲覧用 Kanban、設定プレビュー。

Status: Local implementation complete. FE-01–FE-10 are implemented and locally
verified. Pages are split by route, Tailwind CSS provides the shared responsive
UI system, and Oxlint/Oxfmt run in CI. Staging Cognito/API delivery and
production tenant-isolation acceptance remain external gates. The local
Spec Kit snapshot/checkpoint resume path is connected through Task 100; the
Spec Kit capability remains disabled until managed-runtime staging acceptance.

Final local verification on 2026-12-01 passed: OpenAPI type-generation check,
Oxlint, Oxfmt check, TypeScript 7/Vite production build, Bun unit tests, and all
19 Playwright E2E tests. No locally runnable FE-01–FE-10 item remains. Closing
the external gates requires an approved staging Cognito/API deployment and a
production-like tenant-isolation run; neither is present in this workspace.

## 技術構成

React + TypeScript 7 + Vite の SPA。Bun をパッケージマネージャーと実行環境に使う。TanStack Router でルートと絞り込みの URL を管理し、TanStack Query で API データの取得と更新を管理する。フォームの入力状態は React で始める。

## 実装順

| ID | 優先度 | タスクと完了条件 | 依存 |
| --- | --- | --- | --- |
| FE-01 | implemented locally | Cognito access token と scope、同一オリジン API、ローカル Vite proxy、所属テナント一覧 API と画面選択を実装。PostgreSQL 統合テストと mock E2E で確認。実環境の callback、token 更新、logout と配信先の検証は未完了。 | — |
| FE-02 | complete | Router、QueryClient、型チェック、ビルド、テナント付きルート、404・エラー画面を用意。Bun と TypeScript 7 でビルド成功。 | — |
| FE-03 | implemented locally | PKCE ログイン、元の画面への復帰、session storage、token 更新、同一オリジン API、401・403 表示、キャッシュ破棄、Cognito logout endpoint への遷移を追加。同時 refresh を共有しログアウト時に完了を待つ。callback の code と state は処理前にアドレスバーから除去。更新中のログアウトと未要求 callback の拒否を含む模擬 OIDC/API の E2E を追加。API 404/409 の安全な表示と再読み込みも確認。2026-11-29 の Playwright 全19件が通過。実 Cognito callback・token 更新・logout、API 配信設定での実動作検証は未完了。 | FE-01, FE-02 |
| FE-04 | implemented locally | 既存 Run 一覧・詳細・成果物メタデータを接続し、サーバー側 Agent 絞り込みと実行中の定期取得を追加。PostgreSQL/API 統合テストで種別別件数・不正種別・テナント分離を確認し、mock E2E でテナント切替と成果物表示を確認。実 Cognito を含む統合検証は未完了。 | FE-03 |
| FE-05 | complete | GitHub Installation と Factory 有効 Repository の選択、Task入力、Direct 既定値、Spec Kit 工程と YAML コピーを実装。API は Owner/Admin 権限を維持。Playwright で対象Repositoryの絞り込み・入力・コピー・直接URLを確認。 | FE-02 |
| FE-06 | implemented locally | Owner/Admin 専用の `GET /coding-agent/capabilities` と `POST /coding-agent/runs` を追加。実行フラグ、Factory/モデル/GitHub Integration の有効性、固定の実行可能組合せをサーバーで検証し、Run・Web task・監査記録・Outbox を同一トランザクションで作成。`Idempotency-Key` の再送と内容衝突を検証。UI はサーバーが有効と返した場合だけ作成し Run 詳細へ遷移。Capabilities・Direct Run作成・IdempotencyのPostgreSQL統合テストを2026-11-29に実行して通過。Playwright E2E 19件、Go全体テスト、型生成、frontend build/unit testも通過。実環境配信は未完了。 | FE-03, FE-05、Task 100 item 10 |
| FE-07 | implemented locally | Task 102 `GET R/subprocess` とOwner/Admin専用承認Decision API/OpenAPI型を実装し、Run可視性・no-store・snapshot digest/fencing・公開参照除外・stale revision・冪等性をPostgreSQL統合テストで確認。Run詳細に工程・状態・承認概要・成果物メタデータとOwner/Admin限定の承認/却下操作を接続し、成功時にRun/Subprocess表示を再取得。Playwrightで承認revision送信とMemberへの操作非表示を確認。Decision APIはDBに承認決定を記録し、標準Scheduler Outboxへ次Attempt作成を通知。Task 100のローカルRuntime resume接続は完了。Spec Kit実行Capabilityはmanaged-runtime staging受け入れまでdefault-off。 | Task 100 items 7–9、Task 102 |
| FE-08 | implemented locally | CI に Bun の型チェック・ビルド、単体テスト、Playwright を追加。mock API で Run 閲覧・403/404/409・ローカルログアウト、直リンクと設定コピー、サーバーが許可した構成での Run 作成、artifact downloadとdigest mismatch、承認操作のOwner表示・Member非表示を検証。2026-11-29 に `go test ./...`、API 型生成チェック、frontend build/unit test、Playwright E2E 19件、Capabilities/Web Run作成のPostgreSQL統合テストを通過。ステージング配信と実環境でのテナント分離検証は外部環境がなく未完了。 | FE-03〜07、Task 103 |
| FE-09 | implemented locally | 閲覧用 Kanban と一覧切替、ページ範囲、状態分類、Repository ID と詳細へのリンクを追加。Run 詳細からキャンセルAPIとartifact ticket→Resource Plane Gateway downloadを接続し、サイズ/SHA-256検証後に保存。成功・digest mismatchのPlaywright E2Eを追加。Gateway origin mapは信頼済みTerraform設定が必要でAWS配備は未検証。承認待ちはAPI-07に依存。 | FE-04、API-07、Task 103 |
| FE-10 | implemented locally | テナント、Run一覧/Kanban、Run詳細、新規Run、認証Callbackをページ単位のファイルに分割。Tailwind CSS 4のresponsive UI基盤と共通コンポーネントクラスを導入し、一覧・詳細・承認待ち・成果物・Run作成フォームを再設計。oxlintをReact/TypeScript correctness lintとして、oxfmtを整形とCI checkとして追加。TypeScript 7 build、OpenAPI生成差分、Bun unit、Playwright 19件、lint/format checkが通過。 | FE-01〜FE-09 |

## 認証調査メモ

既存 API は Cognito access token と `hako/api` scope を検証し、検証済み subject を Hako User に対応付けてテナント所属を検査する。CLI 用 Cognito client は authorization code flow を利用する。SPA の callback・CORS・token 保持・更新・ログアウトとテナント一覧取得は FE-01 で決定し、配信環境で検証する。参照は [Cognito API 認証](../docs/cognito-api-auth.md) と [テナント認証](../docs/tenant-identity-and-rbac.md)。

Workspace、Runner、管理設定は別フェーズで要件を整理する。

## 残っている実行ゲート

- Cognito 実クライアント callback/token refresh/logout と API same-origin 配信設定は、許可済みステージング環境がないため未検証。CI は mock OIDC/API での回帰確認。
- Spec Kit状態の読み取り、Owner/Admin限定の承認操作、Decision API、ローカルRuntimeのCheckpoint/decision復元は実装済み。Spec Kit capabilityはmanaged-runtime staging受け入れまでdefault-off。
- Console 利用 API は `frontend/openapi.yaml` を正本にTypeScript型を生成し、CIで生成差分を検査。OpenAPIは全Control Plane routeを網羅していない。

## API インターフェース

以下の `T` は `/v1/tenants/{tenant_id}`、`R` は `T/workload-runs/{run_id}`。提案ルートは実装前に Go 側と合意し、OpenAPI に定義する。

| ID | 操作 | リクエストとレスポンス | 状態 |
| --- | --- | --- | --- |
| API-01 | ログイン・セッション・テナント一覧 | `GET /v1/tenants?limit=100&offset=0` は認証済みユーザーの所属テナント ID・名前・ロールを返す。既存 `GET T/membership` は選択済みテナントの確認に使う。 | 一覧 API と画面を実装済み |
| API-02 | リポジトリを選ぶ | `GET T/github/installations` と `GET T/github/installations/{installation_id}/repositories`。フォームには表示名と installation/repository ID を使う。 | 既存 API と Owner/Admin 向けプレビュー選択を接続。Factory有効Repositoryのみ選べる |
| API-03 | Run 一覧 | `GET T/workload-runs?kind=agent&limit=20&offset=0` → `{items,total,limit,offset}`。種別を絞り込んだ total とページを返す。 | 実装済み。種別未指定の既存動作を維持 |
| API-04 | Run 詳細 | `GET R` → Workload Run と成果物メタデータ。UI で使用する状態、日時、Subprocess、エラーコードの公開項目と旧データの既定値を確定する。 | 一覧/詳細へ接続済み。公開 DTO を確認 |
| API-05 | 選択可能な構成を取得 | `GET T/coding-agent/capabilities?installation_id=…&repository_id=…` → 現在実行可能な Runtime・Agent・Subprocess の組み合わせと既定値。 | 実装済み。Owner/Admin認可、Repository Factory opt-in、モデルアクセス・approved credential、Tenant-owned GitHub integration、default-off実行フラグを検証。現在は `agentcore / hako-coding-agent / direct` だけを返し、UIにも実行可否を表示。未対応組合せは返さない。 |
| API-06 | Coding Agent Run を作成 | `POST T/coding-agent/runs`。本体は installation/repository ID、commit SHA、task、runtime、agent、subprocess。 `Idempotency-Key` を受け、作成した Run ID と状態を返す。コミット形式・権限・組み合わせはサーバーが検証する。 | 実装済み。DirectのWeb起点taskを既存 Workload Run に保存し、task・Run・監査記録・Outboxを同一 transaction で作成。Capabilities・Run作成・Idempotency のPostgreSQL統合テストを2026-11-29に実行して通過。 |
| API-07 | 進捗と承認待ちを取得 | `GET R/subprocess` → 工程、状態、成果物 ID、承認 ID とrevision。内部参照はサーバー側で解決する。 | API・OpenAPI型・認可/redactionのPostgreSQL統合テストを実装。Runtimeがsnapshotを発行するまでは`available:false,state:unavailable`を返す。 |
| API-08 | 承認・却下 | 提案 `POST R/subprocess/approvals/{approval_id}/decision`。decision と expected_revision を送り、更新後の状態を返す。古い revision は 409。承認と再開イベント登録をサーバー側で処理する。 | Decision API、snapshot revision/fencing検証、冪等な決定記録、Runをqueuedへ戻す処理、標準`workload_run.schedule_requested` Outbox登録を実装しPostgreSQL統合テストで確認。UI操作はFE-07に実装済み。Runtimeが保存済みWorkflow/Checkpointと決定を復元してresumeする部分は未接続。 |
| API-09 | キャンセル・成果物取得 | `POST R/cancel` と、構成で有効な場合の `POST R/artifacts/{artifact_id}/download-ticket`。 | キャンセルとticket→trusted Gateway URLのdownloadをRun詳細に接続。Task 103参照 |

### 契約の受け入れ条件

- Console が使う公開 API の OpenAPI 定義から TypeScript 型を生成し、CI で生成差分を検出する。Go API integration と Browser E2E を使って応答・認可を確認する。OpenAPI はConsole利用分のみで、全Control Plane APIの記述ではない。
- Go API の `{error:{code,message}}` 形式を確認し、認証切れ・権限不足・対象なし・競合を画面で区別する。既存の存在秘匿用 404 を維持する。
- 一覧・詳細は既存のテナントと依頼者の可視性に従う。追加 API もテナントと Run の組み合わせを検証する。
- FE-03〜05 は API-01〜04 を対象とし、設定プレビューはローカルで生成する。FE-06 は API-05〜06、FE-07 は API-07〜08 に依存する。
