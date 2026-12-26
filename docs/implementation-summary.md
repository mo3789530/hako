# Hako 実装状況のまとめ

更新日: 2026-12-26

このページは、実装と受け入れ状況の入口です。個別の仕様と[タスク台帳](../tasks/README.md)を詳細の正とします。

## 実行先と現在の状態

| 機能 | 実行先 | 実装・受け入れ状況 |
| --- | --- | --- |
| GitHub Actions / 承認済み Claude Code Action | Resource Plane の Lambda MicroVM | Admission、Runner起動、結果、cleanupをfake/PostgreSQLで検証済み。実AWSのimage、IAM、network、GitHub連携は未受入。 |
| Hako Coding Agent | Amazon Bedrock AgentCore Runtime | attempt固定、source/proposal契約、Worker、AWS SDK adapter、専用queue、default-off Lambda consumerを実装。Runtime image、独立検証接続、実AWS隔離・cleanupは未受入。 |
| 管理Workspace / VS Code | Resource Plane の Lambda MicroVM | API、Gateway、Guest、永続storageを実装。実AWS MicroVM上のWorkspace受け入れは未実施。 |
| ローカルWorkspace VM | Cloud Hypervisor + KVM | ローカルAPI、IDP、Outbox worker、Controller、Gatewayを接続。v54.1でVM lifecycle、Guest boot、Agent heartbeatを確認。プロジェクト別Dev Container CLIとGuest内rootless containerd接続を実装。Cloud Hypervisor受け入れは未実施。 |
| ローカルWorkspace container | Podman | ローカルControl Planeからcontainer lifecycleと永続`/workspace`を扱い、Hako CLIからプロジェクトコンテナを起動・操作可能。Guest Agentを介した`hako shell`/`exec`は未対応。 |

## 設計上の境界

- Control PlaneはTenant認可、Workspace/Run状態、attempt識別、結果公開可否を保持します。
- Resource Planeはruntime、queue、IAM、Guest lifecycleを実行します。queue messageやrepository内容からprovider、role、sessionを選ばせません。
- RepositoryとWorkflowのコードは隔離対象です。GitHub書込み資格情報や広いAWS権限をGuest/AgentCore sessionへ渡しません。
- Local Workspaceとmanaged Lambda MicroVMは別の運用profileです。Local profileはAWS credentialなしで起動できます。

## 仕様書の入口

1. [実行アーキテクチャ](execution-architecture.md) — 機能ごとの実行先、信頼境界、lifecycle invariant。
2. [Local Workspace with Cloud Hypervisor](local-workspace-cloud-hypervisor.md) — Linux/KVM上のローカルVM構築と起動。
3. [Workspace Lambda MicroVM](workspace-lambda-microvm.md)、[CLI](workspace-cli.md)、[Gateway](workspace-gateway.md) — managed WorkspaceのAPIと接続。
4. [Software Factory](software-factory.md) — GitHub起点のJob/Agent機能。
5. [Coding Agent platform](coding-agent-platform.md) — AgentCoreの実行設計。
6. [タスク台帳](../tasks/README.md) — 実装順、依存関係、進捗、外部受入ゲート。

WorkspaceごとのプロジェクトDev Containerについては
[Workspace Dev Containers](workspace-devcontainers.md) と
[Task 104](../tasks/task-104-workspace-project-devcontainers.md)を参照してください。

## ローカルで動かす

`make dev-local-workspace-web` はローカルAPI、loopback-only IDP、Workspace worker/controller、Web Consoleを起動します。GatewayとHako CLIは起動しません。Runtimeは既定でPodmanです。Cloud Hypervisor VMにはLinux/KVM、Guest image、launch profileを設定します。詳細な環境変数と手順は[Cloud Hypervisor runbook](local-workspace-cloud-hypervisor.md)を参照してください。

Hako CLIはローカルIDPでログインし、同じControl Plane APIを使います。Podman profileでプロジェクトDev Containerを起動する手順は[Workspace Dev Containers](workspace-devcontainers.md)を参照してください。`hako shell`、`hako exec`などGuest対話CLIのCloud Hypervisor受け入れは、VM移行後の再確認が残っています。

## 受け入れ待ち

- **Local Workspace CLI** — Task 98。Cloud Hypervisor上で対話CLI、checkout、VS Code、SSH、cold-resume後の動作を確認します。Firecrackerでの過去の成功記録はTask 98内に保存しています。
- **Managed runtime** — Task 99。Workspace、Runner、AgentCoreのMicroVM、IAM、network、artifact、cleanupを承認済みstagingで検証します。
- **GitHub/AWS連携** — taskごとに必要な実Installation、証明書/KMS、cross-account IAM、Webhook/Checks、migrationをstagingで確認します。

AWS資格情報、account設定、GitHub App、実行承認がない項目は、ローカル作業だけで完了扱いにしません。
