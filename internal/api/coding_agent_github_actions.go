package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/deploypolicy"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/idgen"
	"github.com/mo3789530/hako/internal/store/audit"
	"github.com/mo3789530/hako/internal/store/quotas"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
)

const maxGitHubActionsCodingAgentRequestBytes = 400 << 10

var errGitHubActionsCodingAgentCapabilityUnavailable = errors.New("GitHub Actions Coding Agent capability is unavailable")

type githubActionsCodingAgentRunRequest struct {
	Task string `json:"task"`
}

func createGitHubActionsCodingAgentRun(pool transaction.Beginner, config WorkspaceCreateConfig) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
		if pool == nil || !config.WorkloadRunsEnabled || !config.CodingAgentRunsEnabled ||
			config.GitHubActionsCodingAgentOIDCVerifier == nil || len(config.GitHubActionsCodingAgentWorkflowRefs) == 0 {
			return c.JSON(http.StatusServiceUnavailable, errorResponse{Error: errorBody{Code: "coding_agent_unavailable", Message: "GitHub Actions Coding Agent Run creation is not enabled"}})
		}
		token, ok := bearerToken(c.Request().Header.Get(echo.HeaderAuthorization))
		if !ok {
			return c.JSON(http.StatusUnauthorized, errorResponse{Error: errorBody{Code: "unauthorized", Message: "A valid GitHub Actions OIDC token is required"}})
		}
		claims, err := config.GitHubActionsCodingAgentOIDCVerifier.VerifyCodingAgentRun(
			c.Request().Context(), token, config.GitHubActionsCodingAgentWorkflowRefs)
		if errors.Is(err, deploypolicy.ErrUnavailable) {
			return c.JSON(http.StatusServiceUnavailable, errorResponse{Error: errorBody{Code: "identity_verifier_unavailable", Message: "GitHub Actions identity verification is temporarily unavailable"}})
		}
		if err != nil {
			return c.JSON(http.StatusUnauthorized, errorResponse{Error: errorBody{Code: "unauthorized", Message: "A valid GitHub Actions OIDC token is required"}})
		}
		var request githubActionsCodingAgentRunRequest
		if err := decodeGitHubActionsCodingAgentRequest(c, &request); err != nil {
			if isRequestTooLarge(err) {
				return requestTooLarge(c)
			}
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request", Message: "A task up to 64 KiB is required"}})
		}
		request.Task = strings.TrimSpace(request.Task)
		if request.Task == "" || len(request.Task) > 64<<10 || !utf8.ValidString(request.Task) || strings.IndexByte(request.Task, 0) >= 0 {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request", Message: "A task up to 64 KiB is required"}})
		}
		installationID, err := strconv.ParseInt(strings.TrimSpace(c.Param("installation_id")), 10, 64)
		if err != nil || installationID <= 0 {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request", Message: "A valid GitHub Installation is required"}})
		}
		repositoryParts := strings.SplitN(claims.Repository, "/", 2)
		repositoryID, repositoryIDErr := strconv.ParseInt(claims.RepositoryID, 10, 64)
		if len(repositoryParts) != 2 || repositoryIDErr != nil || repositoryID <= 0 {
			return c.JSON(http.StatusUnauthorized, errorResponse{Error: errorBody{Code: "unauthorized", Message: "A valid GitHub Actions OIDC token is required"}})
		}
		if !strings.HasPrefix(claims.Ref, "refs/heads/") {
			return c.JSON(http.StatusUnauthorized, errorResponse{Error: errorBody{Code: "unauthorized", Message: "A default-branch GitHub Actions run is required"}})
		}
		tenantID := domain.TenantID(strings.TrimSpace(c.Param("tenant_id")))
		if tenantID == "" {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request", Message: "A Tenant is required"}})
		}
		runID, err := idgen.New("run_")
		if err != nil {
			return databaseUnavailable(c)
		}
		eventID, err := idgen.New("evt_")
		if err != nil {
			return databaseUnavailable(c)
		}
		now := time.Now().UTC()
		idempotencyKey := "github-actions-" + claims.RepositoryID + "-" + claims.RunID + "-" + claims.RunAttempt

		result, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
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
					AND lower(repository.owner_login)=lower($4) AND lower(repository.repository_name)=lower($5)
					AND installation.status='active' AND installation.suspended_at IS NULL`, tenantID, installationID,
				claims.RepositoryID, repositoryParts[0], repositoryParts[1]).
				Scan(&defaultBranch, &factoryEnabled, &modelEnabled, &modelCredentialReady, &githubIntegrationReady)
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.WorkloadRun{}, workloads.ErrNotFound
			}
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			if claims.Ref != "refs/heads/"+defaultBranch {
				return domain.WorkloadRun{}, workloads.ErrNotFound
			}
			if !factoryEnabled || !modelEnabled || !modelCredentialReady || !githubIntegrationReady {
				return domain.WorkloadRun{}, errGitHubActionsCodingAgentCapabilityUnavailable
			}
			commitSHA := claims.SHA
			deliveryIdentity := sha256.Sum256([]byte(claims.RepositoryID + ":" + claims.RunID + ":" + claims.RunAttempt))
			deliveryID := "gha_" + hex.EncodeToString(deliveryIdentity[:])
			run := domain.WorkloadRun{ID: domain.WorkloadRunID(runID), TenantID: tenantID, Kind: domain.WorkloadAgent,
				CorrelationID: RequestIDFromContext(c.Request().Context()), GitHubInstallation: installationID, GitHubRepository: repositoryID,
				CommitSHA: commitSHA, Ref: defaultBranch, TriggerEvent: "github_actions", TriggerBranch: defaultBranch,
				RuntimeClass: "standard", SubprocessType: "direct", SubprocessVersion: "1", TrustLevel: domain.WorkloadUntrusted,
				IdempotencyKey: idempotencyKey, TimeoutSeconds: int64(workloads.DefaultTimeout / time.Second), CreatedAt: now}
			task := workloads.AgentTaskRecord{SourceType: "github_actions", IntegrationID: "", DeliveryID: deliveryID,
				InstallationID: installationID, RepositoryID: run.GitHubRepository, DefaultBranch: defaultBranch,
				CommitSHA: commitSHA, Title: "GitHub Actions Coding Agent task", Body: request.Task}
			stored, created, err := workloads.CreateOrGetFromGitHubActions(ctx, tx, task, run)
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
				return domain.WorkloadRun{}, fmt.Errorf("enqueue GitHub Actions Coding Agent Run: %w", err)
			}
			details, err := json.Marshal(map[string]any{"kind": stored.Kind, "github_repository_id": stored.GitHubRepository,
				"source": "github_actions", "workflow_ref": claims.JobWorkflowRef, "workflow_run_id": claims.RunID,
				"workflow_run_attempt": claims.RunAttempt, "subprocess_type": stored.SubprocessType})
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			actorName := "GitHub Actions " + claims.Repository + " run " + claims.RunID + " attempt " + claims.RunAttempt
			if err := audit.AppendSystem(ctx, tx, audit.Event{TenantID: tenantID, ActorType: "system", ActorName: actorName,
				Action: "workload_run.create", TargetType: "workload_run", TargetID: string(stored.ID), Details: details, OccurredAt: now}); err != nil {
				return domain.WorkloadRun{}, err
			}
			return stored, nil
		})
		if errors.Is(err, workloads.ErrNotFound) {
			return tenantNotFound(c)
		}
		if errors.Is(err, errGitHubActionsCodingAgentCapabilityUnavailable) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "coding_agent_capability_unavailable", Message: "Coding Agent execution is not enabled for this Repository"}})
		}
		if errors.Is(err, workloads.ErrAgentTaskConflict) || errors.Is(err, workloads.ErrIdempotencyConflict) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "idempotency_conflict", Message: "GitHub Actions run identity conflicts with an existing Run"}})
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

func bearerToken(header string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	return token, token != "" && !strings.ContainsAny(token, " \t\r\n")
}

func decodeGitHubActionsCodingAgentRequest(c *echo.Context, destination any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, maxGitHubActionsCodingAgentRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain one JSON value")
		}
		return err
	}
	return nil
}
