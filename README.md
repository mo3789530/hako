# Hako Architecture Design

実装状況の入口は[実装まとめ](docs/implementation-summary.md)、Runtime placementと共有lifecycleは[実行アーキテクチャ](docs/execution-architecture.md)を参照してください。

## 1. 概要

Hakoは、**Lambda MicroVMを中心としたマルチテナント型Remote Development Platform**です。

ユーザーはローカルPCやブラウザからWorkspaceを作成し、VS Code、Shell、開発用DB、コンテナなどを安全に利用できます。

Hakoの基本思想は次の4層です。

```text
Control Plane
    = 管理・認証・状態管理

Resource Plane
    = 実際のAWSリソース操作

Data Plane
    = Developer ↔ Workspace通信

Workspace Runtime
    = Lambda MicroVM
```

Hakoでは以下を重要な設計原則とします。

```text
Workspace != MicroVM

Control Plane != Resource Plane

Control Plane != Data Plane

Hako User Identity != AWS IAM Identity
```

GitHubを開発の入口、Hakoを実行・環境・自動化の中核とする **Hako Software Factory** を段階的に実装しています。GitHub App/Webhook、Repository Registry、Pipeline/Job、ephemeral self-hosted runner、Checks API、Agent Workloadの仕様と現状は[Hako Software Factory](docs/software-factory.md)、実装済み範囲と受入ゲートは[実装まとめ](docs/implementation-summary.md)を参照してください。

## ドキュメント

文書は[テーマ別ドキュメント目次](docs/README.md)から探せます。全体像と開発環境を読んだあと、関心領域の設計・運用文書へ進んでください。実装タスクの順序と進捗は[タスク一覧](tasks/README.md)、設計判断の記録は[ADR一覧](docs/README.md#設計判断adr)にあります。

## ローカルでビルド・実行

ローカル開発用バイナリは `make build` で `build/` に作成します。API、ローカル IDP、Workspace worker/controller、Gateway、Hako CLIが作成されます。API、IDP、worker/controller、Web Consoleを起動する場合は次を使います。

Make ターゲットや `scripts/` 内の補助スクリプトの役割は[開発スクリプト案内](scripts/README.md)にまとめています。

```sh
make dev-local-workspace-web
```

このターゲットはGatewayとHako CLIを起動しません。CLIは別のterminalから実行します。`hako shell` / `hako exec` にはWorkspace Gatewayも別途起動してください。

既定の Runtime は Podman です。Cloud Hypervisor のローカル VM を使う場合は、Linux/KVM と Guest image、launch profile を用意し、次のように指定します。

```sh
HAKO_LOCAL_WORKSPACE_RUNTIME=cloud-hypervisor \
HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY=/path/to/cloud-hypervisor \
HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC=/path/to/cloud-hypervisor-launch.json \
HAKO_DEFAULT_WORKSPACE_IMAGE=localhost/hako-workspace-init:local-native \
make dev-local-workspace-web
```

Hako CLI はローカル IDP にログインして使います。`make dev-local-workspace-web` を起動した後、次の設定でログインできます。

```sh
HAKO_COGNITO_DOMAIN=http://127.0.0.1:8787 \
HAKO_COGNITO_CLIENT_ID=hako-local-dev \
HAKO_API_URL=http://127.0.0.1:8080 \
build/hako login
```

Podman Runtime は Workspace の作成・状態管理に対応します。`hako shell` / `hako exec` など Guest との対話操作には Cloud Hypervisor Runtime が必要です。Cloud Hypervisor への CLI 実 VM smoke は移行後の再確認が残っています。詳しい準備と受け入れ状況は[ローカル Workspace の Cloud Hypervisor 手順](docs/local-workspace-cloud-hypervisor.md)、CLI の使い方は[Workspace CLI](docs/workspace-cli.md)を参照してください。

## 2. 全体アーキテクチャ

```text
                         Developer

                ┌──────────┴──────────┐
                │                     │
             Hako CLI              Browser
                │                     │
                └──────────┬──────────┘
                           │
                     HTTPS / OIDC
                           │
                           ▼
┌─────────────────────────────────────────────────┐
│             CONTROL PLANE ACCOUNT               │
│                                                 │
│ Cognito                                         │
│ API Gateway                                     │
│                                                 │
│ Hako API Lambda                                 │
│ Scheduler Lambda                               │
│ Reconciler Lambda                              │
│ Dispatcher Lambda                              │
│ Operation Result Consumer                      │
│ Cleanup Lambda                                 │
│                                                 │
│ Aurora DSQL                                    │
│                                                 │
│ Command / Result SQS                           │
└────────────────────────┬────────────────────────┘
                         │
                   Hako Command
                         │
                         ▼
┌─────────────────────────────────────────────────┐
│             RESOURCE PLANE ACCOUNT              │
│                                                 │
│ Resource Queue                                  │
│      │                                          │
│      ▼                                          │
│ Resource Controller Lambda                      │
│      │                                          │
│      ├── Lambda MicroVM                         │
│      ├── EFS                                    │
│      ├── Network Connector                      │
│      └── IAM                                    │
│                                                 │
│ Hako Gateway                                    │
└────────────────────────┬────────────────────────┘
                         │
                    HTTPS / WSS
                         │
                         ▼
               ┌──────────────────┐
               │ Lambda MicroVM   │
               │                  │
               │ hako-agent       │
               │ VS Code Server   │
               │ code-server      │
               │ Docker/containerd│
               │ App              │
               │ PostgreSQL       │
               │ Redis            │
               └──────────────────┘
```

## 3. AWSアカウント構成

Control PlaneとResource Planeは、**AWSアカウント単位で分離**します。

```text
AWS Organizations

├── Management Account
│
├── Hako Control Account
│
├── Resource Account Tokyo-01
│
├── Resource Account Tokyo-02
│
└── Resource Account US-01
```

Management Accountには通常のHako workloadを配置しません。

基本原則は、

```text
Management Account
    !=

Control Plane Account
    !=

Resource Plane Account
```

です。

将来的には、

```text
Customer AWS Account
      │
      └── Hako Resource Plane
```

というBYOCにも対応します。

## 4. Control Plane

Control PlaneはHako全体の **System of Record** です。

基本的にGo + AWS Lambdaで構成します。

```text
API Gateway
      │
      ▼
Hako API Lambda

Scheduler Lambda

Reconciler Lambda

Dispatcher Lambda

Cleanup Lambda
```

Control Planeの責務は、

```text
Authentication
Tenant
User
RBAC
Workspace
Desired State
Observed State
Placement
Quota
Billing
Session
Resource Mapping
Operation
```

です。

逆に、Control PlaneはAWS Resource Accountのリソースを直接操作しません。

## 5. Aurora DSQL

Control Planeの唯一の永続DBとして **Aurora DSQL** を利用します。

```text
Lambda
   │
   │ IAM Authentication
   ▼
Aurora DSQL
```

RDS Proxyは使用しません。

DB Passwordも基本的には保持しません。

IAM Roleを利用します。

```text
Hako API Lambda
      │
      │ dsql:DbConnect
      ▼
Aurora DSQL
```

Migration専用Roleだけ、

```text
dsql:DbConnectAdmin
```

を付与します。

## 6. DSQLの役割

DSQLには、

```text
tenants
users
tenant_members

workspaces
workspace_status

resource_planes
resource_plane_status

placements

resource_bindings

operations
operation_events

services
volumes

sessions

outbox_events
```

などを保存します。

Hakoの基本モデルは、

```text
Tenant
   │
   ▼
Workspace
   │
   ▼
Placement
   │
   ▼
Resource Plane
   │
   ▼
Resource Binding
   │
   ▼
Actual AWS Resource
```

です。

## 7. Workspace

Hakoで最も重要な概念です。

```text
Workspace != MicroVM
```

Workspaceは論理的・永続的なリソースです。

```text
Workspace

tenant
owner

runtime class
image

desired state
observed state

services
volumes
ports
sessions

placement
```

一方、MicroVMは一時的なComputeです。

```text
Workspace
   │
   ▼
MicroVM #1
   │
 terminate
   ▼
MicroVM #2
```

MicroVMが変わってもWorkspace IDは変わりません。

MVPではTenantあたり、削除完了前のWorkspaceを最大10件までとします。StoreはQuota slotをWorkspace/Operation/Outboxと同じDB transactionで確保し、同時作成でも上限を超えないようにします。Quota超過のHTTP応答はWorkspace作成APIの実装時に追加します。詳細は[Workspace上限と閲覧権限](docs/workspace-limits-and-visibility.md)を参照してください。

## 8. Workspace State

Desired StateとObserved Stateを分離します。

例えば、

```text
desired_state
    running

observed_state
    provisioning
```

です。

状態遷移は、

```text
pending
   ↓
provisioning
   ↓
running
   ↓
suspended
```

のようになります。

Reconcilerは、

```text
Desired State
      !=
Observed State
```

を検出してOperationを発行します。

## 9. Resource Plane

Resource Planeは、**Executor**として設計します。

Resource Planeには永続DBを持たせません。

```text
Resource Plane
│
├── Resource Controller
├── Gateway
├── IAM Role
│
└── AWS Resources
```

Resource Controllerは、

```text
Receive Operation
      ↓
AWS API
      ↓
Create / Update / Delete
      ↓
Report Result
```

を担当します。

Control PlaneのDSQLへ直接接続させません。

## 10. Resource Controller

Resource Controllerも基本的にはGo + Lambdaです。

```text
SQS
 │
 ▼
Resource Controller Lambda
 │
 ├── MicroVM API
 ├── EFS API
 └── Network API
```

AWS Credentialは保存しません。

```text
Resource Controller
      │
      ▼
IAM Role
      │
      ▼
AWS
```

です。

Control PlaneからCross Account AssumeRoleでAWSを操作する方式は基本採用しません。

## 11. Operation

Control PlaneからResource Planeへの操作はOperationとして扱います。

例:

```text
operation_id = op_123

workspace_id = ws_456

type =
ensure_running
```

Resource Planeは必ずidempotentにします。

```text
同じOperation
      ↓
2回受信
      ↓
同じ結果
```

となるようにします。

## 12. Aurora DSQLのOCC

Aurora DSQLはOptimistic Concurrency Controlを利用するため、Hako側もリトライ前提にします。

```text
Transaction
    │
 Conflict
    │
    ▼
Retry
```

特に、

```text
Workspace作成
+
Operation作成
```

などは1トランザクションで処理します。

## 13. Operation Queue

DB自体をQueueとして強く使わず、

```text
Aurora DSQL
     │
     ▼
Transactional Outbox
     │
     ▼
Dispatcher
     │
     ▼
SQS
```

にします。

これにより、

```text
DB commit成功
SQS send失敗
```

による不整合を防ぎます。

## 14. Resource Planeの登録情報

Resource Planeは複数存在できます。

```text
rp-tokyo-01

provider = aws
region   = ap-northeast-1

capabilities:

microvm
persistent-volume
container
private-network
```

Control Planeは、

```text
rp-tokyo-01
```

しか意識しません。

具体的な、

```text
AWS Account ID
VPC
Subnet
Security Group
EFS
IAM Role
```

などはResource Plane固有設定として扱います。

## 15. Placement

WorkspaceとMicroVMを直接結びつけません。

```text
Workspace
     │
     ▼
Placement
     │
     ▼
Resource Plane
```

とします。

例えば、

```text
ws_123
    ↓
rp_tokyo_01
```

です。

SchedulerがPlacementを決めます。

将来的には、

```text
Region
Capacity
Tenant policy
Cost
Enterprise isolation
```

などを考慮できます。

## 16. MicroVM

基本モデルは、Workspaceごとに同時に最大1つのMicroVM Allocationを持つ形です。
MicroVMは交換可能な実行資源であり、Workspaceと同じ寿命ではありません。

```text
1 Workspace
→ 0..1 current Lambda MicroVM Allocation
```

です。

ただしWorkspaceとMicroVM IDは別管理です。
Lambda MicroVMは最大8時間で終了する可能性があり、suspendは同じVMの
memory/local diskを保つだけです。終了後の自動置換にはEFS永続化とagent復旧が必要で、
Task 44/45完了までは有効化しません。詳細は[Workspace Runtime契約](docs/workspace-lambda-microvm.md)。

`small`/`standard`/`large`はHakoのRuntime Class名であり、AWS APIへCPU・memoryを
MicroVMごとのRun引数として渡すものではありません。各有効profileは固定MicroVM
image/versionのbaseline sizingに対応付けます。AWSはbaseline CPU/memoryを実行中に課金し、
超過分は実使用時間、さらにsnapshot read/write/storageとdata transferを別に課金します。
実profileの費用と起動性能は専用Lambda MicroVM PoCで測定するまで未確定です。

Hako側では、

```text
small

standard

large
```

という抽象化されたRuntime Classを使います。

例:

```text
standard

Baseline
4 GB RAM
2 vCPU

Peak
16 GB RAM
8 vCPU

Disk
16 GB
```

この値はMicroVM Imageのbaseline sizingです。AWSの公開サイズ表では4 GiB baseline / 2 vCPUに対して最大16 GiB / 8 vCPUへburstし、disk上限は16 GiBです。`RunMicrovm`のdurationは1–28,800秒で、Hakoの24時間Run要求はLambda起動前に拒否します。Lambda MicroVMはARM64のみです。Quota、cold start、nested container、cgroup、Tenant間network/filesystem隔離の実動作はTask 61のPoC待ちで、Runtime Class名やAWSのVM隔離だけではHakoの各境界を保証しません。[Lambda MicroVM runtime constraints](docs/lambda-microvm-workloads.md)

## 17. MicroVM内部

標準Workspace Imageは、

```text
Lambda MicroVM

├── hako-agent
├── sshd
├── VS Code Server
├── code-server
├── Git
├── Go
├── Node
├── Docker/containerd
│
├── Application
├── PostgreSQL
└── Redis
```

などを含みます。

## 18. hako-agent

Go製の軽量Agentです。

```text
hako-agent

├── exec
├── shell
├── PTY
├── process management
├── SSH bridge
├── port forward
├── file transfer
├── container management
├── service management
└── heartbeat
```

できるだけstatic binaryにします。

MicroVMの外部入口は基本的にhako-agentへ集約します。

## 19. Container

MicroVM内部では、

```text
Docker / containerd
```

を利用可能にします。

既存プロジェクトは、

```bash
docker compose up
```

も利用できます。

Hako独自のService Catalogとも共存します。

## 20. `hako add`

最終的なUXは名前だけでWorkspaceを解決する形を目指します。現時点のCLIではTenant IDとWorkspace IDを明示します。

```bash
hako add <tenant-id> <workspace-id> postgres [instance-name]
hako add <tenant-id> <workspace-id> redis [instance-name]
hako services <tenant-id> <workspace-id>
hako service usage <tenant-id> <workspace-id>
hako service rotate-credentials <tenant-id> <workspace-id> postgres
```

現時点の`hako add`は認証・認可済みAPIを通じてdesired-state metadataを登録し、revision付きOutbox commandをWorkspace PlacementのResource Plane queueへ配送します。Resource Plane consumerはGuestを呼ぶ直前にHMACでControl Planeから最新Service revision/stateを取得するため、古いSQS recordは実行せず最新状態へreconcileします。その後、durable journal上のLambda MicroVM bindingを再検証し、port 8080限定の短命AWS tokenとone-use CapabilityでGuestを呼び、HMAC状態報告を返します。Terraformにはdefault-offのqueue/event-source/IAM wiringと監視alarmを追加しましたが、mock plan検証のみでAWSには未適用です。Workspace init imageには`nerdctl-full`と、別途version/SHA-256固定するARM64 `slirp4netns`を含める構成、root initがrootless containerdを起動・監督する`HAKO_WORKSPACE_SERVICES_ENABLED=true` opt-inを追加しました（既定off）。PostgreSQL資格情報は`hako service rotate-credentials`でgeneration付きに更新し、Guest側適用とhealth確認後にSecrets Managerの`AWSCURRENT`を進めます。ARM64イメージの実ビルドとLambda MicroVM内でのコンテナ起動、ネットワーク・resource limit、AWS接続は未検証です。Service削除は旧MicroVM世代を含むcleanup確認までtombstoneを保持しますが、実環境での動作確認は未完了です。登録直後の状態は`observed_state=pending`であり、実環境のhealthcheck完了を意味しません。詳細は[Workspace Agent shell and PTY](docs/workspace-agent-shell.md)、[Service credentials](docs/workspace-service-secrets.md)、[Task 84](tasks/task-84-workspace-service-runtime.md)を参照してください。

```bash
hako add postgres
```

すると、

```text
Service Catalog
      ↓
postgres template
      ↓
hako-agent
      ↓
containerd
      ↓
PostgreSQL
```

です。初期CatalogはPostgreSQLとRedisに限定し、公式ARM64 manifest digestでimageを固定し、resource limits、private-only ports、volume/healthcheckを固定します。digest更新時はCatalog変更とレビューが必要です。MySQL/MinIOは未提供です。API/CLIの挙動と現在の制約は[Workspace CLI](docs/workspace-cli.md)を参照してください。

## 21. Service Catalog

例えば、

```yaml
name: postgres

image: postgres:18

ports:
  - 5432

resources:
  memory: 1Gi
  cpu: 0.75

volume:
  path: /var/lib/postgresql/data

healthcheck:
  command:
    - pg_isready
```

のような内部定義を持ちます。

## 22. Storage

用途別にStorageを分離します。

```text
Source Code
    ↓
EFS

Development DB
    ↓
MicroVM Local Disk

Artifact / Backup
    ↓
S3

Persistent DB
    ↓
RDS / Aurora
```

基本的には、

```text
/workspace
    ↓
EFS
```

にします。

## 23. EFS

Workspace単位でEFS Access Pointを利用します。

```text
EFS

├── ws-001 Access Point
├── ws-002 Access Point
└── ws-003 Access Point
```

MicroVMが再作成されても、

```text
/workspace
```

は残ります。

## 24. Development DB

例えば、

```bash
hako add postgres
```

は、

```text
MicroVM Local Container
```

として動かします。

開発用なので高速性を優先します。

本当に永続DBが必要な場合は、

```bash
hako db create postgres --persistent
```

のような別機能として、

```text
RDS / Aurora
```

を利用します。

## 25. Authentication

ユーザー認証は、

```text
Amazon Cognito User Pool
```

です。

CLIでは、

```bash
hako login
```

↓

```text
Browser
   ↓
Cognito
   ↓
OAuth2 Authorization Code + PKCE
   ↓
Hako CLI
```

とします。

ユーザーへ、

```text
AWS Access Key

AWS Secret Access Key

IAM User
```

は配布しません。

## 26. Authorization

CognitoはIdentityを担当。

Hako DBがAuthorizationを担当します。

```text
Cognito sub
      │
      ▼
User
      │
      ▼
tenant_members
      │
      ▼
Tenant
      │
      ▼
Workspace
```

Cognito Groupは、

```text
hako-user
hako-admin
```

などプラットフォーム権限に限定します。

TenantそのものはDSQLで管理します。

## 27. Session

Workspaceアクセスには短期間の **Hako Session Ticket** を使います。

```text
Cognito JWT
      │
      ▼
Control Plane
      │
 Workspace RBAC
      │
      ▼
Hako Session Ticket
```

Ticketには例えば、

```text
user_id
tenant_id
workspace_id
resource_plane_id

permissions:
  vscode
  shell
  port-forward

expires_at
jti
```

を含めます。

## 28. Gateway

GatewayはLambdaにはしません。

長時間の、

```text
VS Code
SSH
Terminal
Port Forward
WebSocket
```

を扱うためです。

例えば、

```text
ECS/Fargate
```

などの常駐サービスにします。

GatewayはSSH Bastionではありません。

役割は、

```text
Session validation
Authorization
Routing
Stream proxy
Rate limiting
Audit
```

です。

## 29. Gatewayへの接続

GatewayにはSSHでは接続しません。

外部公開は基本、

```text
HTTPS / WSS
TCP 443
```

だけです。

```text
22
3000
5432
6379
8080
```

などは公開しません。

## 30. VS Code

ローカルVS CodeはRemote SSH互換を提供します。

```text
VS Code
   │
   │ SSH
   ▼
OpenSSH
   │
ProxyCommand
   ▼
hako ssh-proxy
   │
   │ WSS/TLS :443
   ▼
Hako Gateway
   │
   ▼
hako-agent
   │
   ▼
localhost:22
```

つまり、

```text
SSH
inside
WebSocket
inside
TLS
```

です。

インターネットにTCP/22は出ません。

## 31. Browser IDE

Browserからは、

```bash
hako open api-dev
```

で、

```text
Browser
   │
HTTPS/WSS
   ▼
Gateway
   │
   ▼
code-server
```

です。

code-serverはHako本体ではなく、**Hakoが管理するIDE Process**として扱います。

## 32. Port Forward

例えば、

```bash
hako forward api-dev 5432
```

これは最終UXの名前指定例です。現行MVPはTenant/Workspace IDを指定し、
`hako forward <tenant-id> <workspace-id> <remote-port> [local-port]`で
`127.0.0.1`だけに待受けます。CLIから任意の宛先ホストは指定できません。
詳細は[Workspace CLI](docs/workspace-cli.md)を参照してください。

すると、

```text
Local PC

127.0.0.1:5432
      │
      ▼
hako CLI
      │
      │ WSS
      ▼
Gateway
      │
      ▼
hako-agent
      │
      ▼
127.0.0.1:5432

PostgreSQL
```

となります。

DBポートは外部公開されません。

## 33. Data Plane

Control Planeを開発データの経路にしません。

```text
User
 │
 │ Session発行
 ▼
Control Plane

User
 │
 │ Data
 ▼
Resource Plane Gateway
 │
 ▼
MicroVM
```

です。

つまり、

```text
Control Plane
    =
Management

Gateway
    =
Data Plane
```

です。

## 34. PC切断時

ConnectionとWorkspace Lifecycleを分離します。

```text
CONNECTED
   ↓
network lost
   ↓
DISCONNECTED
   ↓
Grace Period
   ↓
IDLE
   ↓
Suspend
```

PC接続が切れても、

```text
MicroVM
containers
PostgreSQL
code-server
```

は即停止しません。

## 35. Terminal Session

TerminalもConnectionとは分離します。

```text
Terminal Session
     !=
Network Connection
```

例えば、

```text
PTY
 ↓
bash
 ↓
go test
```

をMicroVM側に保持できます。

MVPではtmux利用でも構いません。

## 36. Security

Hakoの基本セキュリティ原則です。

実装の確認結果と未完了の受入条件は[Security review](docs/security-review.md)を参照してください。既知Go脆弱性の修正とCI検査を追加しています。実AWSの隔離・権限・運用確認は後続タスクです。

```text
No Public SSH

No Public Database Port

No Public Application Port

No AWS Credential on Client

Short-lived Session

Workspace-level Authorization

Tenant Isolation

Resource Account Isolation

IAM Role only

Audit Everything
```

## 37. AWS Resource Tag

作成するAWSリソースには、

```text
hako:managed-by=hako

hako:tenant-id=...

hako:workspace-id=...

hako:operation-id=...
```

などを付けます。

Control Plane DBとAWS actual stateがずれた場合も、タグから再発見できます。

## 38. Secret管理

DSQLには基本的にSecretを直接保存しません。

```text
DSQL
  │
  │ secret_ref
  ▼
Secrets Manager
```

とします。

AWS credentialはそもそも保存せずIAM Roleを使用します。

## 39. Development Environment

Hako自身の開発環境はDev Containerで統一します。

```text
Dev Container

├── Go
├── AWS CLI
├── Docker-in-Docker
├── PostgreSQL client
├── Redis client
├── protobuf
├── gopls
└── lint tools
```

ホストのDocker Socketは基本的にmountせず、

```text
Docker-in-Docker
```

を利用します。

## 40. Runtime Abstraction

Runtimeはinterface化します。

```go
type Runtime interface {
    EnsureRunning(...)
    Suspend(...)
    Resume(...)
    Delete(...)
}
```

最初は、

```text
Runtime

├── fake
└── aws-lambda-microvm
```

です。

将来的には、

```text
Firecracker
On-prem
Private Cloud
```

を追加できます。

## 41. Hako CLI

目標とする最終UXは、

```bash
hako login

hako create api-dev
hako wait api-dev --state running

hako code api-dev

hako open api-dev

hako shell api-dev

hako add postgres
hako add redis

hako services

hako forward api-dev 5432

hako suspend api-dev
hako resume api-dev

hako delete api-dev
```

現行MVPの`hako shell`/`hako forward`はWorkspace名ではなくTenant IDと
Workspace IDを受け取ります。実装済み範囲と接続方法は
[Workspace CLI](docs/workspace-cli.md)を参照してください。

程度まで単純化します。

## 42. Hakoの最終的な責務分離

```text
Cognito
    =
Who are you?


Aurora DSQL
    =
What should exist?


Scheduler
    =
Where should it run?


Resource Controller
    =
Make it exist.


AWS
    =
What actually exists?


Gateway
    =
How do you connect?


hako-agent
    =
What can you do inside the Workspace?


MicroVM
    =
Isolation boundary.
```

## 43. 最終アーキテクチャ

```text
                          Developer
                              │
                    ┌─────────┴─────────┐
                    │                   │
                  CLI                 Browser
                    │
                    ▼
                 Cognito
                    │
                    ▼

              CONTROL PLANE
┌────────────────────────────────────────────┐
│                                            │
│ API Gateway                                │
│                                            │
│ API Lambda                                 │
│ Scheduler                                  │
│ Reconciler                                 │
│ Dispatcher                                 │
│ Result Consumer                            │
│                                            │
│ Aurora DSQL                                │
│                                            │
│ Tenant                                     │
│ Workspace                                  │
│ Placement                                  │
│ Operation                                  │
│ Session                                    │
│                                            │
│ Command / Result SQS                       │
└───────────────────┬────────────────────────┘
                    │
              Command / Result
                    │
                    ▼

              RESOURCE PLANE
┌────────────────────────────────────────────┐
│                                            │
│ Resource Controller Lambda                 │
│                                            │
│             AWS APIs                       │
│                │                           │
│       ┌────────┼────────┐                  │
│       ▼        ▼        ▼                  │
│   MicroVM     EFS     Network              │
│       │                                    │
│       ▼                                    │
│   hako-agent                               │
│                                            │
│   Gateway ◄────────── Developer            │
│       │                                    │
│       │ WSS / HTTPS                        │
│       ▼                                    │
│   Workspace                                │
│                                            │
└────────────────────────────────────────────┘
```

## 44. Hakoのコアコンセプト

最も重要なのは、

```text
Tenant
   ↓
Workspace
   ↓
Placement
   ↓
Resource Plane
   ↓
Runtime Allocation
```

というモデルです。

そして、

```text
Control Plane
    =
System of Record

Resource Plane
    =
Executor

Gateway
    =
Zero Trust Workspace Proxy

MicroVM
    =
Isolation

Aurora DSQL
    =
Global Control State
```

という責務分離を維持します。

Hakoは最初は **Lambda MicroVMを使ったRemote Development Environment** として構築しますが、この構造であれば、将来的には **AI Agent Sandbox、CI Runner、BYOC、オンプレFirecracker、複数リージョンResource Plane** まで同じControl Planeで扱える基盤へ拡張できます。
