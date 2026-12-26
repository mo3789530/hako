.PHONY: check-arm64-podman-build validate-workspace-agent-keys build-workload-microvm-services-image build-workspace-microvm-image check-workspace-image-build-host
.PHONY: build-workspace-gateway-image

# ARM64 Podman builds execute RUN commands from the target image. On x86_64,
# fail early unless a QEMU binfmt_misc handler is already installed.
check-arm64-podman-build:
	@host_arch=$$(uname -m); \
	if [ "$$host_arch" = "aarch64" ]; then exit 0; fi; \
	for handler in /proc/sys/fs/binfmt_misc/qemu-aarch64 /proc/sys/fs/binfmt_misc/qemu-aarch64-static; do \
		if [ -r "$$handler" ] && grep -q '^enabled$$' "$$handler"; then exit 0; fi; \
	done; \
	echo "ARM64 Podman image builds require an aarch64 host or enabled qemu-aarch64 binfmt_misc handler" >&2; \
	exit 1

HAKO_WORKSPACE_SERVICES_ENABLED ?= false
HAKO_WORKSPACE_AGENT_VSOCK_ENABLED ?= false
HAKO_PREVIEW_TICKET_KEY_ID ?=

validate-workspace-agent-keys:
	@test -n "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" -a -s "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" || (echo "set HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE to a non-empty public-key JSON file" >&2; exit 1)
	go run ./cmd/tools/hako-workspace-keycheck -file "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" -require-id "$(HAKO_PREVIEW_TICKET_KEY_ID)"

build-workload-microvm-services-image: check-arm64-podman-build build-workload-microvm-artifact
	@test -n "$(HAKO_NERDCTL_FULL_ARCHIVE)" || (echo "set HAKO_NERDCTL_FULL_ARCHIVE to a reviewed nerdctl-full Linux ARM64 archive" >&2; exit 1)
	@test -n "$(HAKO_NERDCTL_FULL_VERSION)" || (echo "set HAKO_NERDCTL_FULL_VERSION to the exact nerdctl release" >&2; exit 1)
	@test -n "$(HAKO_NERDCTL_FULL_SHA256)" || (echo "set HAKO_NERDCTL_FULL_SHA256 to the reviewed archive digest" >&2; exit 1)
	@test -n "$(HAKO_CNI_PLUGINS_VERSION)" || (echo "set HAKO_CNI_PLUGINS_VERSION to the exact CNI plugins version in nerdctl-full" >&2; exit 1)
	@test -s "$(HAKO_NERDCTL_FULL_ARCHIVE)" || (echo "nerdctl-full archive is missing or empty" >&2; exit 1)
	@test -n "$(HAKO_SLIRP4NETNS_BINARY)" || (echo "set HAKO_SLIRP4NETNS_BINARY to a reviewed Linux ARM64 slirp4netns binary" >&2; exit 1)
	@test -n "$(HAKO_SLIRP4NETNS_VERSION)" || (echo "set HAKO_SLIRP4NETNS_VERSION to the exact slirp4netns release" >&2; exit 1)
	@test -n "$(HAKO_SLIRP4NETNS_SHA256)" || (echo "set HAKO_SLIRP4NETNS_SHA256 to the reviewed binary digest" >&2; exit 1)
	@test -s "$(HAKO_SLIRP4NETNS_BINARY)" || (echo "slirp4netns binary is missing or empty" >&2; exit 1)
	@set -e; archive_entries=$$(tar -tzf "$(HAKO_NERDCTL_FULL_ARCHIVE)"); \
	for required in bin/nerdctl bin/containerd bin/containerd-rootless.sh bin/rootlesskit libexec/cni/firewall share/doc/nerdctl-full/README.md; do \
		printf '%s\n' "$$archive_entries" | grep -Fxq "$$required" || { echo "nerdctl-full archive is missing $$required" >&2; exit 1; }; \
	done
	cp "$(HAKO_NERDCTL_FULL_ARCHIVE)" build/workload-microvm/nerdctl-full-linux-arm64.tar.gz
	cp "$(HAKO_SLIRP4NETNS_BINARY)" build/workload-microvm/slirp4netns-aarch64
	cp images/workload-agent/Dockerfile.services build/workload-microvm/Dockerfile.services
	podman build --arch arm64 --tag hako-workload-agent:local-base -f build/workload-microvm/Dockerfile build/workload-microvm
	podman build --arch arm64 --build-arg HAKO_WORKLOAD_BASE_IMAGE=hako-workload-agent:local-base --build-arg NERDCTL_FULL_VERSION="$(HAKO_NERDCTL_FULL_VERSION)" --build-arg NERDCTL_FULL_SHA256="$(HAKO_NERDCTL_FULL_SHA256)" --build-arg CNI_PLUGINS_VERSION="$(HAKO_CNI_PLUGINS_VERSION)" --build-arg SLIRP4NETNS_VERSION="$(HAKO_SLIRP4NETNS_VERSION)" --build-arg SLIRP4NETNS_SHA256="$(HAKO_SLIRP4NETNS_SHA256)" --tag hako-workload-agent:services-local -f build/workload-microvm/Dockerfile.services build/workload-microvm

# Builds a distinct root-owned Workspace init image with a separate unprivileged shell Agent. Architecture-matched EFS RPM, nerdctl-full, slirp4netns and code-server inputs are pinned.
HAKO_WORKSPACE_IMAGE_ARCH ?= arm64
HAKO_WORKSPACE_IMAGE_TAG ?= hako-workspace-init:local
ifeq ($(HAKO_WORKSPACE_IMAGE_ARCH),amd64)
HAKO_WORKSPACE_BASE_IMAGE ?= public.ecr.aws/lambda/microvms@sha256:10fe67044ef13e1795b8ae8281fdaa3fe2efb26ecd101e9223beb169c4c373da
else
HAKO_WORKSPACE_BASE_IMAGE ?= public.ecr.aws/lambda/microvms@sha256:b6a34591182b4a1969f57eb24c812582d0c52dc2e40b75b73c0df371bb7aef82
endif

build-workspace-microvm-image: check-workspace-image-build-host
	@test "$(HAKO_WORKSPACE_SERVICES_ENABLED)" = true -o "$(HAKO_WORKSPACE_SERVICES_ENABLED)" = false || (echo "set HAKO_WORKSPACE_SERVICES_ENABLED to true or false" >&2; exit 1)
	@test "$(HAKO_WORKSPACE_AGENT_VSOCK_ENABLED)" = true -o "$(HAKO_WORKSPACE_AGENT_VSOCK_ENABLED)" = false || (echo "set HAKO_WORKSPACE_AGENT_VSOCK_ENABLED to true or false" >&2; exit 1)
	@test -n "$(HAKO_EFS_UTILS_RPM_VERSION)" || (echo "set HAKO_EFS_UTILS_RPM_VERSION to the pinned amazon-efs-utils RPM version" >&2; exit 1)
	@test -n "$(HAKO_OPENSSH_RPM_VERSION)" || (echo "set HAKO_OPENSSH_RPM_VERSION to the pinned OpenSSH RPM version" >&2; exit 1)
	@test -n "$(HAKO_NERDCTL_FULL_ARCHIVE)" || (echo "set HAKO_NERDCTL_FULL_ARCHIVE to a reviewed nerdctl-full Linux $(HAKO_WORKSPACE_IMAGE_ARCH) archive" >&2; exit 1)
	@test -n "$(HAKO_NERDCTL_FULL_VERSION)" || (echo "set HAKO_NERDCTL_FULL_VERSION to the exact nerdctl release" >&2; exit 1)
	@test -n "$(HAKO_NERDCTL_FULL_SHA256)" || (echo "set HAKO_NERDCTL_FULL_SHA256 to the reviewed archive digest" >&2; exit 1)
	@test -n "$(HAKO_CNI_PLUGINS_VERSION)" || (echo "set HAKO_CNI_PLUGINS_VERSION to the exact CNI plugins version in nerdctl-full" >&2; exit 1)
	@test -n "$(HAKO_SLIRP4NETNS_BINARY)" || (echo "set HAKO_SLIRP4NETNS_BINARY to a reviewed Linux $(HAKO_WORKSPACE_IMAGE_ARCH) slirp4netns binary" >&2; exit 1)
	@test -n "$(HAKO_SLIRP4NETNS_VERSION)" || (echo "set HAKO_SLIRP4NETNS_VERSION to the exact slirp4netns release" >&2; exit 1)
	@test -n "$(HAKO_SLIRP4NETNS_SHA256)" || (echo "set HAKO_SLIRP4NETNS_SHA256 to the reviewed binary digest" >&2; exit 1)
	@test -s "$(HAKO_SLIRP4NETNS_BINARY)" || (echo "slirp4netns binary is missing or empty" >&2; exit 1)
	@test -n "$(HAKO_CODE_SERVER_VERSION)" || (echo "set HAKO_CODE_SERVER_VERSION to the pinned code-server version" >&2; exit 1)
	@test -n "$(HAKO_CODE_SERVER_SHA256)" || (echo "set HAKO_CODE_SERVER_SHA256 to the pinned $(HAKO_WORKSPACE_IMAGE_ARCH) archive SHA-256" >&2; exit 1)
	@test -n "$(HAKO_DEVCONTAINER_CLI_ARCHIVE)" || (echo "set HAKO_DEVCONTAINER_CLI_ARCHIVE to the pinned @devcontainers/cli npm archive" >&2; exit 1)
	@test -n "$(HAKO_DEVCONTAINER_CLI_VERSION)" || (echo "set HAKO_DEVCONTAINER_CLI_VERSION to the pinned Dev Container CLI version" >&2; exit 1)
	@test -n "$(HAKO_DEVCONTAINER_CLI_SHA256)" || (echo "set HAKO_DEVCONTAINER_CLI_SHA256 to the pinned Dev Container CLI archive SHA-256" >&2; exit 1)
	@test -n "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" || (echo "set HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE to a public-key JSON file" >&2; exit 1)
	@test -s "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" || (echo "Workspace Agent public-key JSON file is missing or empty" >&2; exit 1)
	$(MAKE) validate-workspace-agent-keys HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE="$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" HAKO_PREVIEW_TICKET_KEY_ID="$(HAKO_PREVIEW_TICKET_KEY_ID)"
	@test -s "$(HAKO_NERDCTL_FULL_ARCHIVE)" || (echo "nerdctl-full archive is missing or empty" >&2; exit 1)
	@test -s "$(HAKO_DEVCONTAINER_CLI_ARCHIVE)" || (echo "Dev Container CLI archive is missing or empty" >&2; exit 1)
	@set -e; archive_entries=$$(tar -tzf "$(HAKO_DEVCONTAINER_CLI_ARCHIVE)"); \
	for required in package/package.json package/devcontainer.js; do \
		printf '%s\n' "$$archive_entries" | grep -Fxq "$$required" || { echo "Dev Container CLI archive is missing $$required" >&2; exit 1; }; \
	done
	@set -e; archive_entries=$$(tar -tzf "$(HAKO_NERDCTL_FULL_ARCHIVE)"); \
	for required in bin/nerdctl bin/containerd bin/containerd-rootless.sh bin/rootlesskit libexec/cni/firewall share/doc/nerdctl-full/README.md; do \
		printf '%s\n' "$$archive_entries" | grep -Fxq "$$required" || { echo "nerdctl-full archive is missing $$required" >&2; exit 1; }; \
	done
	mkdir -p build/workspace-init
	GOOS=linux GOARCH=$(HAKO_WORKSPACE_IMAGE_ARCH) CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/workspace-init/hako-workspace-init ./cmd/guest/hako-workspace-init
	GOOS=linux GOARCH=$(HAKO_WORKSPACE_IMAGE_ARCH) CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/workspace-init/hako-workspace-agent ./cmd/guest/hako-workspace-agent
	GOOS=linux GOARCH=$(HAKO_WORKSPACE_IMAGE_ARCH) CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/workspace-init/hako-local-workspace-guest-init ./cmd/guest/hako-local-workspace-guest-init
	@if [ "$$(realpath -m "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)")" != "$$(realpath -m build/workspace-init/trusted-keys.json)" ]; then install -m 0644 "$(HAKO_WORKSPACE_AGENT_TRUSTED_KEYS_FILE)" build/workspace-init/trusted-keys.json; fi
	install -m 0644 "$(HAKO_NERDCTL_FULL_ARCHIVE)" build/workspace-init/nerdctl-full-linux-$(HAKO_WORKSPACE_IMAGE_ARCH).tar.gz
	install -m 0644 "$(HAKO_DEVCONTAINER_CLI_ARCHIVE)" build/workspace-init/devcontainer-cli.tgz
	install -m 0644 "$(HAKO_SLIRP4NETNS_BINARY)" build/workspace-init/slirp4netns-$(HAKO_WORKSPACE_IMAGE_ARCH)
	install -m 0644 images/workspace-init/Dockerfile build/workspace-init/Dockerfile
	podman build --arch $(HAKO_WORKSPACE_IMAGE_ARCH) --build-arg HAKO_IMAGE_ARCH="$(HAKO_WORKSPACE_IMAGE_ARCH)" --build-arg HAKO_WORKSPACE_BASE_IMAGE="$(HAKO_WORKSPACE_BASE_IMAGE)" --build-arg EFS_UTILS_RPM_VERSION="$(HAKO_EFS_UTILS_RPM_VERSION)" --build-arg OPENSSH_RPM_VERSION="$(HAKO_OPENSSH_RPM_VERSION)" --build-arg NERDCTL_FULL_VERSION="$(HAKO_NERDCTL_FULL_VERSION)" --build-arg NERDCTL_FULL_SHA256="$(HAKO_NERDCTL_FULL_SHA256)" --build-arg CNI_PLUGINS_VERSION="$(HAKO_CNI_PLUGINS_VERSION)" --build-arg SLIRP4NETNS_VERSION="$(HAKO_SLIRP4NETNS_VERSION)" --build-arg SLIRP4NETNS_SHA256="$(HAKO_SLIRP4NETNS_SHA256)" --build-arg CODE_SERVER_VERSION="$(HAKO_CODE_SERVER_VERSION)" --build-arg CODE_SERVER_SHA256="$(HAKO_CODE_SERVER_SHA256)" --build-arg DEVCONTAINER_CLI_VERSION="$(HAKO_DEVCONTAINER_CLI_VERSION)" --build-arg DEVCONTAINER_CLI_SHA256="$(HAKO_DEVCONTAINER_CLI_SHA256)" --build-arg HAKO_WORKSPACE_SERVICES_ENABLED="$(HAKO_WORKSPACE_SERVICES_ENABLED)" --build-arg HAKO_WORKSPACE_AGENT_VSOCK_ENABLED="$(HAKO_WORKSPACE_AGENT_VSOCK_ENABLED)" --tag "$(HAKO_WORKSPACE_IMAGE_TAG)" -f build/workspace-init/Dockerfile build/workspace-init

check-workspace-image-build-host:
	@set -e; host_arch=$$(uname -m); case "$$host_arch" in x86_64) host_arch=amd64 ;; aarch64|arm64) host_arch=arm64 ;; esac; \
	case "$(HAKO_WORKSPACE_IMAGE_ARCH)" in amd64|arm64) ;; *) echo "HAKO_WORKSPACE_IMAGE_ARCH must be amd64 or arm64" >&2; exit 1 ;; esac; \
	if [ "$$host_arch" != "$(HAKO_WORKSPACE_IMAGE_ARCH)" ]; then \
	  handler=qemu-$(HAKO_WORKSPACE_IMAGE_ARCH); \
	  for path in "/proc/sys/fs/binfmt_misc/$$handler" "/proc/sys/fs/binfmt_misc/$${handler}-static"; do \
	    if [ -r "$$path" ] && grep -q '^enabled$$' "$$path"; then exit 0; fi; \
	  done; echo "cross-architecture Workspace OCI builds require enabled $$handler binfmt_misc" >&2; exit 1; \
	fi

# Builds a non-root ARM64 Gateway image locally; publication/deployment remain release operations.
build-workspace-gateway-image: check-arm64-podman-build
	podman build --arch arm64 --tag hako-workspace-gateway:local -f cmd/services/hako-workspace-gateway/Dockerfile .
