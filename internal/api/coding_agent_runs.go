package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/authz"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/idempotency"
	"github.com/mo3789530/hako/internal/idgen"
	"github.com/mo3789530/hako/internal/store/audit"
	"github.com/mo3789530/hako/internal/store/quotas"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
)

var codingAgentCommitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
var errCodingAgentCapabilityUnavailable = errors.New("Coding Agent capability is unavailable for this Repository")

type codingAgentRunCreateRequest struct {
	GitHubInstallationID int64  `json:"github_installation_id"`
	GitHubRepositoryID   int64  `json:"github_repository_id"`
	CommitSHA            string `json:"commit_sha"`
	Task                 string `json:"task"`
	Runtime              string `json:"runtime"`
	Agent                string `json:"agent"`
	Subprocess           string `json:"subprocess"`
}

func createCodingAgentRun(pool transaction.Beginner, config WorkspaceCreateConfig) echo.HandlerFunc {
	return func(c *echo.Context) error {
		user, ok := HakoUserFromContext(c)
		if !ok || pool == nil {
			return databaseUnavailable(c)
		}
		if !config.WorkloadRunsEnabled || !config.CodingAgentRunsEnabled {
			return c.JSON(http.StatusServiceUnavailable, errorResponse{Error: errorBody{Code: "coding_agent_unavailable", Message: "Coding Agent Run creation is not enabled"}})
		}
		var request codingAgentRunCreateRequest
		if err := decodeJSONRequest(c, &request); err != nil {
			if isRequestTooLarge(err) {
				return requestTooLarge(c)
			}
			return invalidCodingAgentRunRequest(c)
		}
		request.CommitSHA = strings.TrimSpace(request.CommitSHA)
		request.Task = strings.TrimSpace(request.Task)
		if request.GitHubInstallationID <= 0 || request.GitHubRepositoryID <= 0 || !codingAgentCommitSHA.MatchString(request.CommitSHA) ||
			request.Task == "" || len(request.Task) > 64<<10 || !utf8.ValidString(request.Task) ||
			request.Runtime != "agentcore" || request.Agent != "hako-coding-agent" || request.Subprocess != "direct" {
			return invalidCodingAgentRunRequest(c)
		}
		idempotencyKey := strings.TrimSpace(c.Request().Header.Get("Idempotency-Key"))
		if idempotency.ValidateKey(idempotencyKey) != nil {
			return invalidCodingAgentRunRequest(c)
		}
		tenantID := domain.TenantID(strings.TrimSpace(c.Param("tenant_id")))
		now := time.Now().UTC()
		runID, err := idgen.New("run_")
		if err != nil {
			return databaseUnavailable(c)
		}
		eventID, err := idgen.New("evt_")
		if err != nil {
			return databaseUnavailable(c)
		}
		run := domain.WorkloadRun{ID: domain.WorkloadRunID(runID), TenantID: tenantID, Kind: domain.WorkloadAgent,
			RequestedBy: user.ID, CorrelationID: RequestIDFromContext(c.Request().Context()),
			GitHubInstallation: request.GitHubInstallationID, GitHubRepository: request.GitHubRepositoryID,
			CommitSHA: request.CommitSHA, TriggerEvent: "web", RuntimeClass: "standard", SubprocessType: "direct", SubprocessVersion: "1",
			TrustLevel: domain.WorkloadUntrusted, IdempotencyKey: idempotencyKey, TimeoutSeconds: int64(workloads.DefaultTimeout / time.Second), CreatedAt: now}
		result, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			if err := requireCodingAgentRepository(c, tx, user.ID, workloadRepositoryKey(run)); err != nil {
				return domain.WorkloadRun{}, err
			}
			var defaultBranch string
			var factoryEnabled, modelEnabled, modelCredentialReady, githubIntegrationReady bool
			err := tx.QueryRow(ctx, `SELECT repository.default_branch,repository.factory_enabled,repository.agent_model_access_enabled,
				EXISTS (SELECT 1 FROM tenant_model_credentials credential
					JOIN tenant_model_credential_bindings credential_binding ON credential_binding.tenant_id=credential.tenant_id
						AND credential_binding.id=credential.binding_id AND credential_binding.provider=credential.provider
						AND credential_binding.purpose=credential.purpose
					WHERE credential.tenant_id=repository.tenant_id AND credential.provider='anthropic'
						AND credential.purpose='native_agent' AND credential.status='active' AND credential_binding.status='approved'),
				EXISTS (SELECT 1 FROM tenant_github_app_installation_bindings app_binding
					JOIN tenant_github_integrations integration ON integration.tenant_id=app_binding.tenant_id
						AND integration.id=app_binding.integration_id AND integration.status='active'
					JOIN github_app_registrations registration ON registration.id=integration.app_registration_id
						AND registration.github_app_id=integration.github_app_id AND registration.mode='tenant_owned'
						AND registration.owner_tenant_id=integration.tenant_id
					JOIN github_credential_bindings github_credential ON github_credential.tenant_id=integration.tenant_id
						AND github_credential.id=integration.credential_binding_id AND github_credential.github_app_id=integration.github_app_id
						AND github_credential.status='approved'
					WHERE app_binding.tenant_id=repository.tenant_id AND app_binding.installation_id=repository.installation_id)
				FROM tenant_github_repositories repository
				JOIN github_app_installation_bindings installation_binding ON installation_binding.tenant_id=repository.tenant_id
					AND installation_binding.installation_id=repository.installation_id
				JOIN tenant_github_installations installation ON installation.tenant_id=installation_binding.tenant_id
					AND installation.installation_id=installation_binding.installation_id
				WHERE repository.tenant_id=$1 AND repository.installation_id=$2 AND repository.github_repository_id=$3
					AND installation.status='active' AND installation.suspended_at IS NULL`, tenantID, request.GitHubInstallationID, request.GitHubRepositoryID).
				Scan(&defaultBranch, &factoryEnabled, &modelEnabled, &modelCredentialReady, &githubIntegrationReady)
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.WorkloadRun{}, workloads.ErrNotFound
			}
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			if !factoryEnabled || !modelEnabled || !modelCredentialReady || !githubIntegrationReady {
				return domain.WorkloadRun{}, errCodingAgentCapabilityUnavailable
			}
			run.Ref = defaultBranch
			run.TriggerBranch = defaultBranch
			task := workloads.AgentTaskRecord{RequestedBy: user.ID, SourceType: "web", InstallationID: request.GitHubInstallationID,
				RepositoryID: request.GitHubRepositoryID, DefaultBranch: defaultBranch, CommitSHA: request.CommitSHA,
				Title: "Web Coding Agent task", Body: request.Task}
			stored, created, err := workloads.CreateOrGetFromWeb(ctx, tx, task, run)
			if err != nil || !created {
				return stored, err
			}
			payload, err := json.Marshal(map[string]any{"schema_version": 1, "tenant_id": tenantID,
				"workload_run_id": stored.ID, "correlation_id": stored.CorrelationID})
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO outbox_events
				(id,aggregate_type,aggregate_id,event_type,payload_json,created_at,published_at,attempt)
				VALUES ($1,'workload_run',$2,'workload_run.schedule_requested',$3,$4,NULL,0)`, eventID, stored.ID, string(payload), now); err != nil {
				return domain.WorkloadRun{}, fmt.Errorf("enqueue Coding Agent Run: %w", err)
			}
			details, err := json.Marshal(map[string]any{"kind": stored.Kind, "github_repository_id": stored.GitHubRepository,
				"source": "web", "subprocess_type": stored.SubprocessType})
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			if err := audit.Append(ctx, tx, audit.Event{TenantID: tenantID, ActorID: user.ID, Action: "workload_run.create",
				TargetType: "workload_run", TargetID: string(stored.ID), Details: details, OccurredAt: now}); err != nil {
				return domain.WorkloadRun{}, err
			}
			return stored, nil
		})
		if errors.Is(err, authz.ErrTenantAccessDenied) || errors.Is(err, authz.ErrRepositoryAccessDenied) || errors.Is(err, workloads.ErrNotFound) {
			return tenantNotFound(c)
		}
		if errors.Is(err, authz.ErrRepositoryActionDenied) {
			return repositoryActionForbidden(c)
		}
		if errors.Is(err, errCodingAgentCapabilityUnavailable) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "coding_agent_capability_unavailable", Message: "Coding Agent execution is not enabled for this Repository"}})
		}
		if errors.Is(err, workloads.ErrAgentTaskConflict) || errors.Is(err, workloads.ErrIdempotencyConflict) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "idempotency_conflict", Message: "Idempotency-Key conflicts with an existing Run"}})
		}
		if errors.Is(err, workloads.ErrQuotaExceeded) || errors.Is(err, quotas.ErrWorkloadQueueQuotaExceeded) || errors.Is(err, quotas.ErrArtifactQuotaExceeded) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "workload_quota_exceeded", Message: "Tenant Workload Run capacity is unavailable"}})
		}
		if err != nil {
			return databaseUnavailable(c)
		}
		return c.JSON(http.StatusAccepted, result)
	}
}

func invalidCodingAgentRunRequest(c *echo.Context) error {
	return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request",
		Message: "active Factory Repository, immutable commit SHA, supported capability combination, task, and Idempotency-Key are required"}})
}
