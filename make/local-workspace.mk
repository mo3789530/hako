.PHONY: check-local-workspace-microvm-host smoke-local-workspace-microvm-boot smoke-local-workspace-controller test-local-workspace-cli-cloud-hypervisor smoke-local-workspace-hako-initrd
.PHONY: test-local-workspace-reconciler test-local-workspace-worker build-local-workspace-reconciler build-local-workspace-worker test-local-idp
.PHONY: build-local-idp test-local-workspace-keygen build-local-workspace-keygen build-local-workspace-stack test-local-workspace-profile
.PHONY: build build-local-workspace-initrd build-local-workspace-native-rootfs test-local-workspace-initrd test-local-workspace-initrd-rekey dev-local-workspace-web

CLOUD_HYPERVISOR ?= cloud-hypervisor
CLOUD_HYPERVISOR_KERNEL ?= /boot/vmlinuz-$(shell uname -r)
CLOUD_HYPERVISOR_KERNEL_CONFIG ?= /boot/config-$(shell uname -r)
CLOUD_HYPERVISOR_INITRD ?= build/local-workspace/workspace-initrd.cpio.gz
CLOUD_HYPERVISOR_VSOCK_MODULE_DIR ?= /lib/modules/$(shell uname -r)
check-local-workspace-microvm-host:
	CLOUD_HYPERVISOR_BIN="$(CLOUD_HYPERVISOR)" ./scripts/check-local-cloud-hypervisor-host.sh

# Boots a disposable static Guest init on the host kernel through Cloud Hypervisor/KVM.
smoke-local-workspace-microvm-boot:
	CLOUD_HYPERVISOR_BIN="$(CLOUD_HYPERVISOR)" CLOUD_HYPERVISOR_KERNEL="$(CLOUD_HYPERVISOR_KERNEL)" CLOUD_HYPERVISOR_INITRD="$(CLOUD_HYPERVISOR_INITRD)" ./scripts/smoke-local-cloud-hypervisor-boot.sh

# Exercises the private local operation API against a real Cloud Hypervisor Guest.
smoke-local-workspace-controller: build-local-workspace-reconciler
	$(PYTHON) scripts/smoke-local-workspace-controller.py "$(CLOUD_HYPERVISOR)"

# Runs the Hako CLI exec client through a real local Gateway and Cloud Hypervisor Guest.
test-local-workspace-cli-cloud-hypervisor:
	@test -n "$(HAKO_LOCAL_WORKSPACE_AGENT_PRIVATE_KEY)" || (echo "set HAKO_LOCAL_WORKSPACE_AGENT_PRIVATE_KEY to the matching local Guest key" >&2; exit 1)
	HAKO_LOCAL_WORKSPACE_AGENT_PRIVATE_KEY="$(HAKO_LOCAL_WORKSPACE_AGENT_PRIVATE_KEY)" CLOUD_HYPERVISOR_BIN="$(CLOUD_HYPERVISOR)" CLOUD_HYPERVISOR_KERNEL="$(CLOUD_HYPERVISOR_KERNEL)" CLOUD_HYPERVISOR_INITRD="$(CLOUD_HYPERVISOR_INITRD)" go test ./cmd/control-plane/hako -tags cloud_hypervisor_workspace_smoke -run '^TestWorkspaceExecCLIThroughCloudHypervisorGuest$$' -count=1 -v

# The Cloud Hypervisor Guest initrd uses virtio PCI and vsock devices; build it with native host modules.
smoke-local-workspace-hako-initrd:
	CLOUD_HYPERVISOR_BIN="$(CLOUD_HYPERVISOR)" CLOUD_HYPERVISOR_KERNEL="$(CLOUD_HYPERVISOR_KERNEL)" CLOUD_HYPERVISOR_KERNEL_CONFIG="$(CLOUD_HYPERVISOR_KERNEL_CONFIG)" CLOUD_HYPERVISOR_INITRD="$(CLOUD_HYPERVISOR_INITRD)" ./scripts/smoke-local-cloud-hypervisor-hako-initrd.sh

# Runs unit/race coverage for the host-local lifecycle and startup reconciler.
test-local-workspace-reconciler:
	GOCACHE="$${GOCACHE:-/tmp/hako-go-cache}" go test -race ./internal/workspaceruntime ./cmd/local/hako-local-workspace-reconciler -count=1

# Runs unit/race coverage for the local Outbox-to-Controller-to-PostgreSQL worker.
test-local-workspace-worker:
	GOCACHE="$${GOCACHE:-/tmp/hako-go-cache}" go test -race ./internal/localoperationworker ./cmd/local/hako-local-workspace-worker ./internal/store/outbox -count=1

# Builds the Linux host-local startup reconciler; no AWS configuration is used.
build-local-workspace-reconciler:
	go build -trimpath -o build/hako-local-workspace-reconciler ./cmd/local/hako-local-workspace-reconciler

# Builds the AWS-free local Workspace Outbox worker.
build-local-workspace-worker:
	go build -trimpath -o build/hako-local-workspace-worker ./cmd/local/hako-local-workspace-worker

# Runs race-enabled tests for the loopback-only local OAuth/JWKS provider.
test-local-idp:
	GOCACHE="$${GOCACHE:-/tmp/hako-go-cache}" go test -race ./internal/localidp ./cmd/local/hako-local-idp -count=1

# Builds the development-only loopback identity provider.
build-local-idp:
	go build -trimpath -o build/hako-local-idp ./cmd/local/hako-local-idp

# Tests/builds the private single-host session, Agent, HMAC and localhost TLS key bundle generator.
test-local-workspace-keygen:
	GOCACHE="$${GOCACHE:-/tmp/hako-go-cache}" go test -race ./cmd/local/hako-local-workspace-keygen -count=1

build-local-workspace-keygen:
	go build -trimpath -o build/hako-local-workspace-keygen ./cmd/local/hako-local-workspace-keygen

# Builds the local Control Plane/CLI/IDP/Gateway/Outbox worker/KVM controller processes.
build-local-workspace-stack: build-local-workspace-keygen build-local-idp build-local-workspace-worker build-local-workspace-reconciler
	mkdir -p build
	go build -trimpath -o build/hako-api ./cmd/control-plane/hako-api
	go build -trimpath -o build/hako-local-workspace-seed ./cmd/local/hako-local-workspace-seed
	go build -trimpath -o build/hako-workspace-gateway ./cmd/services/hako-workspace-gateway
	go build -trimpath -o build/hako ./cmd/control-plane/hako

# Builds the local development binaries; AWS deployable artifacts have separate targets.
build: build-local-workspace-stack

test-local-workspace-profile:
	$(PYTHON) scripts/test-local-workspace-launch-profile.py

# Packages an extracted native-architecture Workspace image rootfs as a Cloud Hypervisor initramfs.
build-local-workspace-initrd:
	@test -n "$(HAKO_LOCAL_WORKSPACE_ROOTFS_DIR)" || (echo "set HAKO_LOCAL_WORKSPACE_ROOTFS_DIR to the extracted native-architecture Workspace image rootfs" >&2; exit 1)
	mkdir -p build/local-workspace
	@case "$$(uname -m)" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo "unsupported host architecture: $$(uname -m)" >&2; exit 1 ;; esac; \
	GOOS=linux GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/local-workspace/hako-local-workspace-guest-init ./cmd/guest/hako-local-workspace-guest-init
	@if [ "$(HAKO_LOCAL_WORKSPACE_INCLUDE_HOST_MODULES)" = true ]; then \
	  ./scripts/package-local-workspace-initrd.sh "$(HAKO_LOCAL_WORKSPACE_ROOTFS_DIR)" build/local-workspace/hako-local-workspace-guest-init build/local-workspace/workspace-initrd.cpio.gz "$(CLOUD_HYPERVISOR_VSOCK_MODULE_DIR)" "$(CLOUD_HYPERVISOR_KERNEL_CONFIG)"; \
	else \
	  ./scripts/package-local-workspace-initrd.sh "$(HAKO_LOCAL_WORKSPACE_ROOTFS_DIR)" build/local-workspace/hako-local-workspace-guest-init build/local-workspace/workspace-initrd.cpio.gz; \
	fi

# Builds and exports a host-native Workspace OCI rootfs, then packages it as a Guest initrd.
build-local-workspace-native-rootfs:
	@set -e; case "$$(uname -m)" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo "unsupported host architecture: $$(uname -m)" >&2; exit 1 ;; esac; \
	$(MAKE) build-workspace-microvm-image HAKO_WORKSPACE_IMAGE_ARCH=$$arch HAKO_WORKSPACE_IMAGE_TAG=localhost/hako-workspace-init:local-native; \
	rootfs=$$(mktemp -d "$${TMPDIR:-/tmp}/hako-local-workspace-rootfs.XXXXXX"); cid=; \
	cleanup() { if [ -n "$$cid" ]; then podman rm -f "$$cid" >/dev/null 2>&1 || true; fi; podman unshare rm -rf "$$rootfs" >/dev/null 2>&1 || true; }; \
	trap cleanup EXIT HUP INT TERM; cid=$$(podman create localhost/hako-workspace-init:local-native); \
	podman export "$$cid" | podman unshare tar -C "$$rootfs" -xf -; \
	podman rm "$$cid" >/dev/null; cid=; \
	podman unshare $(MAKE) build-local-workspace-initrd HAKO_LOCAL_WORKSPACE_ROOTFS_DIR="$$rootfs" HAKO_LOCAL_WORKSPACE_INCLUDE_HOST_MODULES=true

test-local-workspace-initrd:
	./scripts/test-local-workspace-initrd-packaging.sh

test-local-workspace-initrd-rekey:
	$(PYTHON) scripts/test_local_workspace_initrd_rekey.py

# Runs PostgreSQL-backed API, local IdP, Workspace worker/controller, and Web Console.
dev-local-workspace-web:
	bash scripts/dev-local-workspace-web.sh
