# Scripts

スクリプトの多くは Make ターゲットの内部で使う補助処理です。普段は個別のファイルを直接実行せず、`make help` に表示されるターゲットを入口にしてください。

## ローカル開発スタック

| Make ターゲット | Script | 内容 |
| --- | --- | --- |
| `make dev-local-workspace-web` | `dev-local-workspace-web.sh` | PostgreSQL、API、loopback-only IDP、Workspace worker/controller、Web Consoleを起動します。Runtimeは既定でPodman、Cloud Hypervisorは設定で選択します。 |

このコマンドはGatewayやHako CLIを起動しません。必要な環境変数とCloud Hypervisorの準備は[ローカル Workspace runbook](../docs/local-workspace-cloud-hypervisor.md)を参照してください。

## Cloud Hypervisor と Guest image

| Make ターゲット / 用途 | Script | 内容 |
| --- | --- | --- |
| `make check-local-workspace-microvm-host` | `check-local-cloud-hypervisor-host.sh` | Cloud Hypervisor executableとKVM hostの利用条件を確認します。 |
| `make smoke-local-workspace-microvm-boot` | `smoke-local-cloud-hypervisor-boot.sh` | 一時Guestを起動し、VSOCK heartbeat、停止、同じdiskからのcold resumeと永続性を確認します。 `/dev/kvm` が必要です。 |
| `make smoke-local-workspace-hako-initrd` | `smoke-local-cloud-hypervisor-hako-initrd.sh` | Hako Guest initrdのbootとAgent heartbeatを確認します。 |
| `make smoke-local-workspace-controller` | `smoke-local-workspace-controller.py` | 実GuestでControllerのensure、suspend、resume、restart/retry、deleteを確認します。 |
| `make build-local-workspace-initrd` | `package-local-workspace-initrd.sh` | Guest init binaryと抽出済みrootfsからhost向けinitrdを作成します。 |
| `make test-local-workspace-profile` | `test-local-workspace-launch-profile.py` | launch profileの入力検証を確認します。 |
| `make test-local-workspace-initrd` | `test-local-workspace-initrd-packaging.sh` | initrdの構成、Guest binaryのarchitecture、permissionをfixtureで検査します。 |
| `make test-local-workspace-initrd-rekey` | `test_local_workspace_initrd_rekey.py` | 公開鍵やGuest binaryのinitrd差し替え処理をfixtureで検査します。 |

`make-local-cloud-hypervisor-launch-spec.py` はkernel/initrdのdigestを含むprivate launch profileを作ります。 `rekey-local-workspace-initrd.py` は別の出力先に更新済みGuest public keyやbinaryを含むinitrdを作る補助ツールです。

`local_cloud_hypervisor_driver_smoke.go` と `local_cloud_hypervisor_workspace_smoke.go` は上記smoke scriptが呼ぶGo harnessです。直接の常用entrypointではありません。

## AWS とコンテナの検証

| Make ターゲット | Script | 内容 |
| --- | --- | --- |
| `make test-api-lambda-image-smoke` | `test-api-lambda-image-smoke.sh` | API container imageをlocal PostgreSQLへ接続してHTTP動作を検査します。 |
| `make test-api-lambda-rie-smoke` | `test-api-lambda-rie-smoke.sh` | Lambda Web AdapterとRuntime Interface Emulatorのlocal連携を検査します。 |
| `make test-aws-emulator` | `test-aws-emulator.sh` | 一時AWS Emulator containerを起動し、SDK adapter testsの終了後にcontainer/imageを片付けます。DockerまたはPodmanが必要です。 |
| `make test-workspace-podman-network` | `test-workspace-podman-network.sh` | Podman hostのprivate bridge network動作を検査します。 |

## データ補助

`seed-local-workspace.sql` は `build/hako-local-workspace-seed` がローカルTenantとResource Planeを初期化する時に読み込みます。通常はSQLを直接編集・実行せず、`make dev-local-workspace-web` を入口にしてください。
