package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/authz"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
)

type codingAgentCombination struct {
	Runtime    string `json:"runtime"`
	Agent      string `json:"agent"`
	Subprocess string `json:"subprocess"`
}

type codingAgentCapabilitiesResponse struct {
	Enabled               bool                     `json:"enabled"`
	Reason                string                   `json:"reason,omitempty"`
	SupportedCombinations []codingAgentCombination `json:"supported_combinations"`
	Defaults              *codingAgentCombination  `json:"defaults,omitempty"`
}

// getCodingAgentCapabilities reports only combinations the currently deployed
// Hako Agent path can execute. It deliberately does not advertise preview-only
// Claude Code, Codex, MicroVM, or Spec Kit choices as runnable capabilities.
func getCodingAgentCapabilities(pool transaction.Beginner, config WorkspaceCreateConfig) echo.HandlerFunc {
	return func(c *echo.Context) error {
		user, ok := HakoUserFromContext(c)
		if !ok || pool == nil {
			return databaseUnavailable(c)
		}
		tenantID := domain.TenantID(strings.TrimSpace(c.Param("tenant_id")))
		installationID, installationErr := strconv.ParseInt(strings.TrimSpace(c.QueryParam("installation_id")), 10, 64)
		repositoryID, repositoryErr := strconv.ParseInt(strings.TrimSpace(c.QueryParam("repository_id")), 10, 64)
		if tenantID == "" || installationErr != nil || repositoryErr != nil || installationID <= 0 || repositoryID <= 0 {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request", Message: "Tenant, Installation, and Repository are required"}})
		}
		result, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (codingAgentCapabilitiesResponse, error) {
			key := authz.RepositoryKey{TenantID: tenantID, InstallationID: installationID, RepositoryID: repositoryID}
			if err := requireCodingAgentRepository(c, tx, user.ID, key); err != nil {
				return codingAgentCapabilitiesResponse{}, err
			}
			var factoryEnabled, modelEnabled, modelCredentialReady, githubIntegrationReady bool
			err := tx.QueryRow(ctx, `SELECT repository.factory_enabled,repository.agent_model_access_enabled,
				EXISTS (SELECT 1 FROM tenant_model_credentials credential
					JOIN tenant_model_credential_bindings binding ON binding.tenant_id=credential.tenant_id
						AND binding.id=credential.binding_id AND binding.provider=credential.provider AND binding.purpose=credential.purpose
					WHERE credential.tenant_id=repository.tenant_id AND credential.provider='anthropic'
						AND credential.purpose='native_agent' AND credential.status='active' AND binding.status='approved'),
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
				JOIN github_app_installation_bindings binding ON binding.tenant_id=repository.tenant_id
					AND binding.installation_id=repository.installation_id
				JOIN tenant_github_installations installation ON installation.tenant_id=binding.tenant_id
					AND installation.installation_id=binding.installation_id
				WHERE repository.tenant_id=$1 AND repository.installation_id=$2 AND repository.github_repository_id=$3
					AND installation.status='active' AND installation.suspended_at IS NULL`, tenantID, installationID, repositoryID).
				Scan(&factoryEnabled, &modelEnabled, &modelCredentialReady, &githubIntegrationReady)
			if errors.Is(err, pgx.ErrNoRows) {
				return codingAgentCapabilitiesResponse{}, workloads.ErrNotFound
			}
			if err != nil {
				return codingAgentCapabilitiesResponse{}, err
			}
			return runnableCodingAgentCapabilities(config, factoryEnabled, modelEnabled, modelCredentialReady, githubIntegrationReady), nil
		})
		if errors.Is(err, authz.ErrTenantAccessDenied) || errors.Is(err, authz.ErrRepositoryAccessDenied) || errors.Is(err, workloads.ErrNotFound) {
			return tenantNotFound(c)
		}
		if errors.Is(err, authz.ErrRepositoryActionDenied) {
			return repositoryActionForbidden(c)
		}
		if err != nil {
			return databaseUnavailable(c)
		}
		return c.JSON(http.StatusOK, result)
	}
}

func runnableCodingAgentCapabilities(config WorkspaceCreateConfig, factoryEnabled, modelEnabled, modelCredentialReady, githubIntegrationReady bool) codingAgentCapabilitiesResponse {
	if !config.WorkloadRunsEnabled || !config.CodingAgentRunsEnabled {
		return codingAgentCapabilitiesResponse{Enabled: false, Reason: "agent_runs_disabled", SupportedCombinations: []codingAgentCombination{}}
	}
	if !factoryEnabled {
		return codingAgentCapabilitiesResponse{Enabled: false, Reason: "repository_factory_disabled", SupportedCombinations: []codingAgentCombination{}}
	}
	if !modelEnabled || !modelCredentialReady {
		return codingAgentCapabilitiesResponse{Enabled: false, Reason: "agent_model_access_unavailable", SupportedCombinations: []codingAgentCombination{}}
	}
	if !githubIntegrationReady {
		return codingAgentCapabilitiesResponse{Enabled: false, Reason: "github_integration_unavailable", SupportedCombinations: []codingAgentCombination{}}
	}
	defaultCombination := codingAgentCombination{Runtime: "agentcore", Agent: "hako-coding-agent", Subprocess: "direct"}
	return codingAgentCapabilitiesResponse{Enabled: true, SupportedCombinations: []codingAgentCombination{defaultCombination}, Defaults: &defaultCombination}
}
