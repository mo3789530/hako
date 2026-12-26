.PHONY: build-agentcore-coding-agent-image build-agentcore-worker-lambda build-api-lambda build-api-lambda-image test-api-lambda-image-smoke
.PHONY: test-api-lambda-rie-smoke test-aws-e2e-guard test-aws-emulator aws-e2e-preflight build-dispatcher-lambda
.PHONY: build-webhook-processor-lambda build-resource-controller-lambda build-workspace-service-controller-lambda build-health-reporter-lambda build-workspace-idle-reconciler-lambda
.PHONY: build-preview-expiry-lambda build-preview-runtime-dispatch-lambda build-preview-result-consumer-lambda build-workload-controller-lambda build-actions-runner-lambda
.PHONY: build-actions-runner-microvm-image build-workload-microvm-artifact verify-workload-microvm-artifact build-github-checks-consumer-image build-github-broker-image

# Builds the non-root ARM64 AgentCore Runtime image on an x86-64 host without publishing.
build-agentcore-coding-agent-image:
	podman build --platform linux/arm64 --tag hako-coding-agent:local -f coding-agent/Dockerfile coding-agent

build-agentcore-worker-lambda:
	mkdir -p build/agentcore-worker-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o build/agentcore-worker-lambda/bootstrap ./cmd/aws/hako-agentcore-worker-lambda
	cd build/agentcore-worker-lambda && zip -q ../hako-agentcore-worker.zip bootstrap

# Composes the signed Issue command inbox, persisted bounded Agent task, and local Native Agent proposal executor.
build-api-lambda:
	mkdir -p build/api-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/api-lambda/bootstrap ./cmd/control-plane/hako-api
	cd build/api-lambda && zip -q ../hako-api.zip bootstrap

# Builds a single-platform Lambda image locally. ECR publishing is a separate, explicitly authorized step.
build-api-lambda-image:
	docker buildx build --platform linux/arm64 --provenance=false --load -f cmd/control-plane/hako-api/Dockerfile -t hako-api:local .

# Builds/runs the OCI HTTP server on the local host architecture against local PostgreSQL.
test-api-lambda-image-smoke:
	set -e; trap 'podman image rm hako-api:smoke >/dev/null 2>&1 || true' EXIT; \
		podman build --arch amd64 --build-arg TARGETARCH=amd64 -f cmd/control-plane/hako-api/Dockerfile -t hako-api:smoke .; \
		HAKO_DATABASE_URL="$${HAKO_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" HAKO_API_SMOKE_IMAGE=hako-api:smoke ./scripts/test-api-lambda-image-smoke.sh

# Uses AWS's Runtime Interface Emulator to exercise the image's Lambda Web Adapter with API Gateway v2 events.
test-api-lambda-rie-smoke:
	set -e; trap 'podman image rm hako-api:rie-local hako-api:rie-smoke >/dev/null 2>&1 || true' EXIT; \
		podman build --arch amd64 --build-arg TARGETARCH=amd64 -f cmd/control-plane/hako-api/Dockerfile -t hako-api:rie-smoke .; \
		podman build --arch amd64 -f cmd/control-plane/hako-api/Dockerfile.rie-smoke -t hako-api:rie-local .; \
		HAKO_DATABASE_URL="$${HAKO_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" HAKO_API_SMOKE_IMAGE=hako-api:rie-local ./scripts/test-api-lambda-rie-smoke.sh

# Pure validation and mocked STS lookups; never contacts AWS.
test-aws-e2e-guard:
	go test ./internal/awse2e ./cmd/tools/hako-aws-e2e-preflight -count=1

# Starts an isolated, ephemeral AWS Emulator and runs AWS SDK adapter integration tests.
test-aws-emulator:
	./scripts/test-aws-emulator.sh

# Read-only STS identity check; requires explicit HAKO_AWS_E2E_* opt-in/configuration.
aws-e2e-preflight:
	go run ./cmd/tools/hako-aws-e2e-preflight preflight

build-dispatcher-lambda:
	mkdir -p build/dispatcher-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/dispatcher-lambda/bootstrap ./cmd/aws/hako-dispatcher-lambda
	cd build/dispatcher-lambda && zip -q ../hako-dispatcher.zip bootstrap

build-webhook-processor-lambda:
	mkdir -p build/webhook-processor-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/webhook-processor-lambda/bootstrap ./cmd/aws/hako-webhook-processor-lambda
	cd build/webhook-processor-lambda && zip -q ../hako-webhook-processor.zip bootstrap

build-resource-controller-lambda:
	mkdir -p build/resource-controller-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/resource-controller-lambda/bootstrap ./cmd/aws/hako-resource-controller-lambda
	cd build/resource-controller-lambda && zip -q ../resource-controller-lambda.zip bootstrap

build-workspace-service-controller-lambda:
	mkdir -p build/workspace-service-controller-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/workspace-service-controller-lambda/bootstrap ./cmd/aws/hako-workspace-service-controller-lambda
	cd build/workspace-service-controller-lambda && zip -q ../workspace-service-controller-lambda.zip bootstrap

build-health-reporter-lambda:
	mkdir -p build/health-reporter-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/health-reporter-lambda/bootstrap ./cmd/aws/hako-health-reporter-lambda
	cd build/health-reporter-lambda && zip -q ../hako-health-reporter.zip bootstrap

build-workspace-idle-reconciler-lambda:
	mkdir -p build/workspace-idle-reconciler
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/workspace-idle-reconciler/bootstrap ./cmd/aws/hako-workspace-idle-reconciler-lambda
	cd build/workspace-idle-reconciler && zip -q ../hako-workspace-idle-reconciler.zip bootstrap

build-preview-expiry-lambda:
	mkdir -p build/preview-expiry
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/preview-expiry/bootstrap ./cmd/aws/hako-preview-expiry-lambda
	cd build/preview-expiry && zip -q ../hako-preview-expiry.zip bootstrap

build-preview-runtime-dispatch-lambda:
	mkdir -p build/preview-runtime-dispatch
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/preview-runtime-dispatch/bootstrap ./cmd/aws/hako-preview-runtime-dispatch-lambda
	cd build/preview-runtime-dispatch && zip -q ../hako-preview-runtime-dispatch.zip bootstrap

build-preview-result-consumer-lambda:
	mkdir -p build/preview-result-consumer
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/preview-result-consumer/bootstrap ./cmd/aws/hako-preview-result-consumer-lambda
	cd build/preview-result-consumer && zip -q ../hako-preview-result-consumer.zip bootstrap

build-workload-controller-lambda:
	mkdir -p build/workload-controller-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/workload-controller-lambda/bootstrap ./cmd/aws/hako-workload-controller-lambda
	cd build/workload-controller-lambda && zip -q ../hako-workload-controller.zip bootstrap

build-actions-runner-lambda:
	mkdir -p build/actions-runner-lambda
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/actions-runner-lambda/bootstrap ./cmd/aws/hako-actions-runner-lambda
	cd build/actions-runner-lambda && zip -q ../hako-actions-runner.zip bootstrap

# Builds the non-root ARM64 Lambda MicroVM guest image on top of the official, digest-pinned GitHub Runner image. The only caller-provided key is public.
build-actions-runner-microvm-image: check-arm64-podman-build
	@test -n "$(HAKO_ACTIONS_RUNNER_BOOTSTRAP_PUBLIC_KEY_FILE)" || (echo "set HAKO_ACTIONS_RUNNER_BOOTSTRAP_PUBLIC_KEY_FILE to a PUBLIC KEY PEM" >&2; exit 1)
	@test -s "$(HAKO_ACTIONS_RUNNER_BOOTSTRAP_PUBLIC_KEY_FILE)"
	@grep -q '^-----BEGIN PUBLIC KEY-----$$' "$(HAKO_ACTIONS_RUNNER_BOOTSTRAP_PUBLIC_KEY_FILE)"
	@! grep -q 'PRIVATE KEY' "$(HAKO_ACTIONS_RUNNER_BOOTSTRAP_PUBLIC_KEY_FILE)"
	mkdir -p build/actions-runner-microvm
	cp "$(HAKO_ACTIONS_RUNNER_BOOTSTRAP_PUBLIC_KEY_FILE)" build/actions-runner-microvm/actions-runner-bootstrap.pub
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/actions-runner-microvm/hako-actions-runner-guest ./cmd/guest/hako-actions-runner-guest
	cp images/actions-runner/Dockerfile build/actions-runner-microvm/Dockerfile
	podman build --arch arm64 --tag hako-actions-runner:local -f build/actions-runner-microvm/Dockerfile build/actions-runner-microvm

# Packages a Lambda MicroVM code artifact; the supplied file must contain public verification keys only.
build-workload-microvm-artifact:
	@test -n "$(HAKO_AGENT_TRUSTED_KEYS_FILE)" || (echo "set HAKO_AGENT_TRUSTED_KEYS_FILE to a public-key JSON file" >&2; exit 1)
	@test -s "$(HAKO_AGENT_TRUSTED_KEYS_FILE)" || (echo "trusted public-key JSON file is missing or empty" >&2; exit 1)
	mkdir -p build/workload-microvm
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o build/workload-microvm/hako-agent ./cmd/guest/hako-agent
	cp images/workload-agent/Dockerfile build/workload-microvm/Dockerfile
	install -m 0644 "$(HAKO_AGENT_TRUSTED_KEYS_FILE)" build/workload-microvm/trusted-keys.json
	zip -q -j -FS build/hako-workload-microvm.zip build/workload-microvm/Dockerfile build/workload-microvm/hako-agent build/workload-microvm/trusted-keys.json

# Rebuild and verify the deployable ZIP's exact contents, key format, and static ARM64 Agent binary.
verify-workload-microvm-artifact: build-workload-microvm-artifact
	@set -eu; \
	go run ./cmd/tools/hako-agent-keycheck -file "$(HAKO_AGENT_TRUSTED_KEYS_FILE)"; \
	tmpdir=$$(mktemp -d); trap 'rm -rf "$$tmpdir"' EXIT HUP INT TERM; \
	unzip -q build/hako-workload-microvm.zip -d "$$tmpdir"; \
	actual=$$(find "$$tmpdir" -mindepth 1 -maxdepth 1 -type f -printf '%f\n' | sort); \
	expected=$$(printf '%s\n' Dockerfile hako-agent trusted-keys.json | sort); \
	test "$$actual" = "$$expected" || { echo "unexpected workload artifact ZIP contents" >&2; exit 1; }; \
	cmp "$(HAKO_AGENT_TRUSTED_KEYS_FILE)" "$$tmpdir/trusted-keys.json"; \
	readelf -h "$$tmpdir/hako-agent" > "$$tmpdir/elf-header.txt"; \
	grep -Eq 'Class:[[:space:]]+ELF64' "$$tmpdir/elf-header.txt"; \
	grep -Eq 'Machine:[[:space:]]+AArch64' "$$tmpdir/elf-header.txt"; \
	readelf -l "$$tmpdir/hako-agent" > "$$tmpdir/program-headers.txt"; \
	if grep -q INTERP "$$tmpdir/program-headers.txt"; then echo "workload Agent must be statically linked" >&2; exit 1; fi; \
	echo "verified workload MicroVM artifact: exact ZIP contents, public keys, static ELF64/AArch64 Agent"

# Builds an opt-in Lambda MicroVM image variant with a separately-owned
# rootless Job containerd daemon. Services remain disabled in the image.
build-github-checks-consumer-image: check-arm64-podman-build
	podman build --arch arm64 --tag hako-checks-consumer:local -f cmd/services/hako-checks-consumer/Dockerfile .

# Cross-compiles the non-root ARM64 GitHub Credential Broker image; no target-architecture build steps execute.
build-github-broker-image:
	podman build --arch arm64 --tag hako-github-broker:local -f cmd/services/hako-github-broker/Dockerfile .
