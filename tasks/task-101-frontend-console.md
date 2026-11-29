# Task 101 — Hako Web Console

Task 100 の Web UI 実装。初回の対象は Coding Agent の実行一覧・詳細、閲覧用 Kanban、設定プレビュー。

## 技術構成

React + TypeScript 7 + Vite の SPA。Bun をパッケージマネージャーと実行環境に使う。TanStack Router でルートと絞り込みの URL を管理し、TanStack Query で API データの取得と更新を管理する。フォームの入力状態は React で始める。

## 実装順

| ID | 優先度 | タスクと完了条件 | 依存 |
| --- | --- | --- | --- |
| FE-01 | implemented locally | Cognito access token と scope、同一オリジン API、ローカル Vite proxy、所属テナント一覧 API と画面選択を実装。PostgreSQL 統合テストと mock E2E で確認。実環境の callback、token 更新、logout と配信先の検証は未完了。 | — |
| FE-02 | complete | Router、QueryClient、型チェック、ビルド、テナント付きルート、404・エラー画面を用意。Bun と TypeScript 7 でビルド成功。 | — |
| FE-03 | implemented locally | PKCE ログイン、元の画面への復帰、session storage、token 更新、同一オリジン API、401・403 表示、キャッシュ破棄、Cognito logout endpoint への遷移を追加。同時 refresh を共有しログアウト時に完了を待つ。callback の code と state は処理前にアドレスバーから除去。更新中のログアウトと未要求 callback の拒否を含む模擬 OIDC/API の E2E を追加。API 404/409 の安全な表示と再読み込みも確認。2026-11-29 の Playwright 全17件が通過。実 Cognito callback・token 更新・logout、API 配信設定での実動作検証は未完了。 | FE-01, FE-02 |
| FE-04 | implemented locally | 既存 Run 一覧・詳細・成果物メタデータを接続し、サーバー側 Agent 絞り込みと実行中の定期取得を追加。PostgreSQL/API 統合テストで種別別件数・不正種別・テナント分離を確認し、mock E2E でテナント切替と成果物表示を確認。実 Cognito を含む統合検証は未完了。 | FE-03 |
| FE-05 | complete | GitHub Installation と Factory 有効 Repository の選択、Task入力、Direct 既定値、Spec Kit 工程と YAML コピーを実装。API は Owner/Admin 権限を維持。Playwright で対象Repositoryの絞り込み・入力・コピー・直接URLを確認。 | FE-02 |
| FE-06 | implemented locally | Owner/Admin 専用の `GET /coding-agent/capabilities` と `POST /coding-agent/runs` を追加。実行フラグ、Factory/モデル/GitHub Integration の有効性、固定の実行可能組合せをサーバーで検証し、Run・Web task・監査記録・Outbox を同一トランザクションで作成。`Idempotency-Key` の再送と内容衝突を検証。UI はサーバーが有効と返した場合だけ作成し Run 詳細へ遷移。API PostgreSQL 統合テストは実装したが `HAKO_TEST_DATABASE_URL` がないため今回スキップ。Playwright E2E 17件、Go全体テスト、型生成、frontend build/unit test は通過（2026-11-29）。実環境配信・実DB統合検証は未完了。 | FE-03, FE-05、Task 100 item 10 |
| FE-07 | blocked | Spec Kit の進捗・成果物・承認 API は未接続。承認対象 revision と成果物を表示し、サーバーが権限・revision を検証する契約が必要。Task 100 items 7–9 の Adapter・Checkpoint 復元契約が未成立。Task 102でSnapshot contract/storeとDSQLのfenced reference adoptionまでは実装済み。Runtime publish/read bridgeとAPIが未成立。 | Task 100 items 7–9、Task 102 |
| FE-08 | implemented locally | CI に Bun の型チェック・ビルド、単体テスト、Playwright を追加。mock API で Run 閲覧・403/404/409・ローカルログアウト、直リンクと設定コピー、サーバーが許可した構成での Run 作成、artifact downloadとdigest mismatchを検証済み。2026-11-29 に `go test ./...`、API 型生成チェック、frontend build/unit test、Playwright E2E 17件を再実行してすべて通過。Coding Agent API PostgreSQL 統合テストは `HAKO_TEST_DATABASE_URL` 未設定でスキップ。ステージング配信と実環境でのテナント分離検証は外部環境がなく未完了。 | FE-03〜06、Task 103 |
| FE-09 | implemented locally | 閲覧用 Kanban と一覧切替、ページ範囲、状態分類、Repository ID と詳細へのリンクを追加。Run 詳細からキャンセルAPIとartifact ticket→Resource Plane Gateway downloadを接続し、サイズ/SHA-256検証後に保存。成功・digest mismatchのPlaywright E2Eを追加。Gateway origin mapは信頼済みTerraform設定が必要でAWS配備は未検証。承認待ちはAPI-07に依存。 | FE-04、API-07、Task 103 |

## 認証調査メモ

既存 API は Cognito access token と `hako/api` scope を検証し、検証済み subject を Hako User に対応付けてテナント所属を検査する。CLI 用 Cognito client は authorization code flow を利用する。SPA の callback・CORS・token 保持・更新・ログアウトとテナント一覧取得は FE-01 で決定し、配信環境で検証する。参照は [Cognito API 認証](../docs/cognito-api-auth.md) と [テナント認証](../docs/tenant-identity-and-rbac.md)。

Workspace、Runner、管理設定は別フェーズで要件を整理する。

## 残っている実行ゲート

- Cognito 実クライアント callback/token refresh/logout と API same-origin 配信設定は、許可済みステージング環境がないため未検証。CI は mock OIDC/API での回帰確認。
- Spec Kit 状態・承認 API は未実装。UI は実行可能な Direct Run を作成できるが、Spec Kit の進捗・承認表示には接続していない。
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
| API-06 | Coding Agent Run を作成 | `POST T/coding-agent/runs`。本体は installation/repository ID、commit SHA、task、runtime、agent、subprocess。 `Idempotency-Key` を受け、作成した Run ID と状態を返す。コミット形式・権限・組み合わせはサーバーが検証する。 | 実装済み。DirectのWeb起点taskを既存 Workload Run に保存し、task・Run・監査記録・Outboxを同一 transaction で作成。実PostgreSQL統合テストは `HAKO_TEST_DATABASE_URL` 未設定で未実行。 |
| API-07 | 進捗と承認待ちを取得 | 提案 `GET R/subprocess` → 工程、状態、成果物 ID、承認 ID と revision。保存先の内部参照はサーバー側で解決する。 | **未実装・blocked**。現状のAgentCore RuntimeはDirectのみ実行し、Spec Kit AdapterがないためSubprocess工程状態・承認情報の永続データ源がない。Task 100 item 7〜9でWorkflow/Checkpointの読み書き契約が成立してから実装する。 |
| API-08 | 承認・却下 | 提案 `POST R/subprocess/approvals/{approval_id}/decision`。decision と expected_revision を送り、更新後の状態を返す。古い revision は 409。承認と再開イベント登録をサーバー側で処理する。 | **未実装・blocked**。対象approval ID/revisionを発行・保存するWorkflow状態と、権限検証後にRunを再開するAdapter/Outbox契約が未成立。Task 100 item 7〜9の後に実装する。 |
| API-09 | キャンセル・成果物取得 | `POST R/cancel` と、構成で有効な場合の `POST R/artifacts/{artifact_id}/download-ticket`。 | キャンセルとticket→trusted Gateway URLのdownloadをRun詳細に接続。Task 103参照 |

### 契約の受け入れ条件

- Console が使う公開 API の OpenAPI 定義から TypeScript 型を生成し、CI で生成差分を検出する。Go API integration と Browser E2E を使って応答・認可を確認する。OpenAPI はConsole利用分のみで、全Control Plane APIの記述ではない。
- Go API の `{error:{code,message}}` 形式を確認し、認証切れ・権限不足・対象なし・競合を画面で区別する。既存の存在秘匿用 404 を維持する。
- 一覧・詳細は既存のテナントと依頼者の可視性に従う。追加 API もテナントと Run の組み合わせを検証する。
- FE-03〜05 は API-01〜04 を対象とし、設定プレビューはローカルで生成する。FE-06 は API-05〜06、FE-07 は API-07〜08 に依存する。
