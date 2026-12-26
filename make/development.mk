.PHONY: fmt lint lint-python test-python test-python-coverage
.PHONY: test test-integration test-integration-local test-webhook-lifecycle-integration test-tenant-app-proof-integration
.PHONY: test-tenant-github-apps-integration test-actions-runner-lifecycle-integration test-software-factory-e2e test-software-factory-kiri test-native-agent-e2e
.PHONY: test-managed-runtime-local test-managed-runtime-integration test-workload-runtime test-workload-runtime-integration test-job-services-podman
.PHONY: test-workspace-service-runtime-integration test-workspace-podman-network test-artifact-retention-integration test-workspace-idle-lifecycle-integration test-preview-expiry-integration
.PHONY: test-coverage integration-db-up migrate

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './.git/*')

lint:
	go vet ./...
	$(MAKE) lint-python

lint-python:
	@$(PYTHON) -c 'import mypy, ruff' >/dev/null 2>&1 || { echo 'Python lint tools are missing. If this environment has no pip, run: $(PYTHON) -m ensurepip --upgrade; then run: $(PYTHON) -m pip install -e "coding-agent[dev]"' >&2; exit 1; }
	cd coding-agent && $(PYTHON) -m ruff check src tests
	cd coding-agent && $(PYTHON) -m ruff format --check src tests
	cd coding-agent && $(PYTHON) -m mypy src

test-python:
	cd coding-agent && $(PYTHON) -m pytest

test-python-coverage:
	cd coding-agent && $(PYTHON) -m pytest --cov=hako_coding_agent --cov-branch --cov-report=term-missing

test:
	go test ./...

test-integration:
	@test -n "$${HAKO_TEST_DATABASE_URL:-}" || (echo "set HAKO_TEST_DATABASE_URL to a disposable PostgreSQL database" >&2; exit 1)
	go test -tags=integration -p=1 ./... -count=1

test-integration-local:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration -p=1 ./... -count=1

# Uses an isolated schema in the already-running local PostgreSQL database.
test-webhook-lifecycle-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/api -run '^TestWebhookLifecycleE2E$$' -count=1

# Synthetic App pins and fake GitHub proof; isolated schemas; leaves PostgreSQL running.
test-tenant-app-proof-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/api ./internal/githubbroker -run 'TenantAppMetadata|TenantAppVerify|TenantAppProof' -count=1

# Two-Tenant setup, webhook, Run pin, checkout Broker, and draft proof acceptance.
test-tenant-github-apps-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/integration ./internal/api ./internal/githubbroker ./internal/store/githubregistry ./internal/store/githubwebhook -run 'TenantGitHubAppTwoTenant|TenantSetupCallback|TenantAppProof|CheckoutResolver|ResolveAppProofCredential|TenantWebhook' -count=1

# Synthetic GitHub/provider credentials; isolated schemas; leaves PostgreSQL running.
test-actions-runner-lifecycle-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/actionsrunner ./internal/api ./internal/store/githubwebhook ./internal/githubbroker ./internal/githubchecks -run 'ActionsRunner|RunnerGuestRuntime|CleanupWorker|BrokerMTLS' -count=1

# Requires the cached pinned Go image and the already-running local PostgreSQL.
test-software-factory-e2e:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" HAKO_E2E_REQUIRE_PODMAN=1 go test -tags=integration ./internal/workloadjobs -run '^TestSoftwareFactoryPodmanPostgresAndGitHubCheck$$' -count=1
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/api -run '^TestWorkloadRunRoutesEnforceTenantAndRequesterVisibility$$' -count=1
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/workloadcontroller -run '^TestComposedLambdaWorker(ResultAndCleanupProjectsIntoPostgres|CancellationOutboxTerminatesAndProjectsIntoPostgres)$$' -count=1

test-software-factory-kiri: export HAKO_E2E_USE_KIRI = 1
test-software-factory-kiri: test-software-factory-e2e

test-native-agent-e2e:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/workloadjobs -run '^TestIssueCommandToNativeAgentProposalUsesPersistedBoundedContext$$' -count=1

# Local unit acceptance for managed routes. No AWS, GitHub, or PostgreSQL required.
test-managed-runtime-local:
	GOCACHE="$${GOCACHE:-/tmp/hako-go-cache}" go test ./internal/workloadagentcore ./internal/actionsrunner ./internal/workspacesession ./internal/workspacegateway ./internal/workspaceruntime -count=1
	PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=coding-agent/src $(PYTHON) -m unittest discover -s coding-agent/tests -v

# PostgreSQL-backed fake-provider lifecycle acceptance. Never calls AWS/GitHub.
test-managed-runtime-integration: test-actions-runner-lifecycle-integration test-workspace-idle-lifecycle-integration

test-workload-runtime:
	go test -race ./internal/workloadcontroller ./internal/workloadjournal ./internal/dispatcher

test-workload-runtime-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/workloadcontroller ./internal/workloadjobs ./internal/store/workloads -count=1

# Uses the production Job Service engine with a Podman CLI adapter and a local test image.
test-job-services-podman:
	HAKO_JOB_SERVICES_PODMAN_TEST=1 go test -tags=integration ./internal/workloadagent -run '^TestNerdctlJobServicePodmanRuntimeContract$$' -count=1

# Covers Workspace Service Guest/Controller behavior plus its API/Outbox/report lifecycle.
# The PostgreSQL test requires the already-running local development database.
test-workspace-service-runtime-integration:
	go test ./internal/workspaceagent ./internal/workspaceruntime -count=1
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/api -run '^TestTenantMembershipRouteResolvesUserAndRejectsNonMembers$$' -count=1

# Host-only Podman evidence for --internal bridge egress; this is not a
# substitute for the nerdctl/CNI or Lambda MicroVM acceptance gates.
test-workspace-podman-network:
	./scripts/test-workspace-podman-network.sh

# Exercises the signed Resource Plane cleanup API and cross-Plane metadata fence against local PostgreSQL.
test-artifact-retention-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/api -run '^TestResourcePlaneArtifactCleanupIsSignedPlaneScopedAndIdempotent$$' -count=1

# Composes Gateway WSS, signed connection lease API, PostgreSQL idle sweep, and CLI resume option tests.
test-workspace-idle-lifecycle-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration ./internal/api ./cmd/control-plane/hako -run 'TestWorkspaceGatewayDisconnectReconnectFencesIdleSuspendEndToEnd|TestParseWorkspaceActionOptions' -count=1

test-preview-expiry-integration:
	HAKO_TEST_DATABASE_URL="$${HAKO_TEST_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}" go test -tags=integration -cover ./internal/store/previews ./internal/previewcleanup ./internal/previewprovision ./internal/previewdispatch ./internal/previewcontroller ./internal/workloadjobs ./internal/api ./internal/githubbroker -run 'TestCleanupLeaseBackoffRecoveryAndFencedCompletion|TestPreviewCleanupWorkerRetriesAndOnlyReleasesQuotaAfterConfirmation|TestRuntimeWorkerCleansRetiredGenerationsAndReleasesPreviewQuota|TestWorkerFencesAndCompensatesStalePreviewProvision|TestPreviewCommandProducerOutboxAndDispatcherEndToEnd|TestScheduledWorkerSelectsTenantEligibleCapacityAndReleasesAfterCleanup|TestRepositoryPreviewListingAndExpiryBatch|TestPreviewRuntimeGenerationPinsTenantGitHubAppCredentialIdentity|TestPreviewRuntimeGeneration|TestPreviewSourceMaterializer|TestRepositoryPreviewWebhookLifecycleFencesStalePRUpdates|TestRepositoryPreviewConcurrentAdmissionRespectsTenantQuota|TestRepositoryPreviewQuotaConfigurationIncludesPRReservations|TestRepositoryFactorySettingRequiresTenantOwnerAndActiveRegisteredRepository|TestRepositoryPreviewSessionIsTenantScopedAndFencedByPreviewLifecycle|TestPostgresPreviewCheckoutResolverRequiresCurrentClaimAndPinnedTenantApp' -count=1

test-coverage:
	@test -n "$${HAKO_TEST_DATABASE_URL:-}" || (echo "set HAKO_TEST_DATABASE_URL to a disposable PostgreSQL database" >&2; exit 1)
	HAKO_E2E_REQUIRE_PODMAN=1 HAKO_JOB_SERVICES_PODMAN_TEST=1 go test -tags=integration -p=1 -coverpkg=./... -coverprofile=coverage.out ./... -count=1
	go tool cover -func=coverage.out

integration-db-up:
	podman start hako-dev-postgres

migrate:
	go run ./cmd/control-plane/hako-migrate
