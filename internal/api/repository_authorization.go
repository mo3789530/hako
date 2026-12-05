package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/authz"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/store/workspaces"
)

const repositoryAuthorizationSetting = "hako.repository_authorization_enabled"

func repositoryAuthorization(enabled bool) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set(repositoryAuthorizationSetting, enabled)
			return next(c)
		}
	}
}

func repositoryAuthorizationEnabled(c *echo.Context) bool {
	enabled, _ := c.Get(repositoryAuthorizationSetting).(bool)
	return enabled
}

func workloadRepositoryKey(run domain.WorkloadRun) authz.RepositoryKey {
	return authz.RepositoryKey{TenantID: run.TenantID, InstallationID: run.GitHubInstallation, RepositoryID: run.GitHubRepository}
}

func requireWorkloadRepository(c *echo.Context, tx pgx.Tx, member domain.TenantMembership, run domain.WorkloadRun, action authz.RepositoryAction) error {
	return checkWorkloadRepository(c.Request().Context(), tx, member, run, action, repositoryAuthorizationEnabled(c))
}

func checkWorkloadRepository(ctx context.Context, tx pgx.Tx, member domain.TenantMembership, run domain.WorkloadRun, action authz.RepositoryAction, enabled bool) error {
	if !enabled || member.Role == domain.TenantRoleOwner || member.Role == domain.TenantRoleAdmin ||
		(run.GitHubInstallation == 0 && run.GitHubRepository == 0) {
		return nil
	}
	err := authz.RequireRepositoryAction(ctx, tx, member.UserID, workloadRepositoryKey(run), action)
	if errors.Is(err, authz.ErrRepositoryAccessDenied) {
		return workloads.ErrNotFound
	}
	return err
}

func repositoryActionForbidden(c *echo.Context) error {
	return c.JSON(http.StatusForbidden, errorResponse{Error: errorBody{Code: "repository_action_denied", Message: "Repository role does not allow this action"}})
}

func repositoryDiscoveryMember(c *echo.Context, tx pgx.Tx, userID domain.UserID, tenantID domain.TenantID) (domain.UserID, error) {
	ctx := c.Request().Context()
	if !repositoryAuthorizationEnabled(c) {
		_, err := authz.RequireTenantRole(ctx, tx, userID, tenantID, domain.TenantRoleOwner, domain.TenantRoleAdmin)
		return "", err
	}
	member, err := authz.RequireTenantMembership(ctx, tx, userID, tenantID)
	if err != nil || member.Role == domain.TenantRoleOwner || member.Role == domain.TenantRoleAdmin {
		return "", err
	}
	return userID, nil
}

func requireCodingAgentRepository(c *echo.Context, tx pgx.Tx, userID domain.UserID, key authz.RepositoryKey) error {
	ctx := c.Request().Context()
	if !repositoryAuthorizationEnabled(c) {
		_, err := authz.RequireTenantRole(ctx, tx, userID, key.TenantID, domain.TenantRoleOwner, domain.TenantRoleAdmin)
		return err
	}
	return authz.RequireRepositoryAction(ctx, tx, userID, key, authz.RepositoryRun)
}

func getWorkspaceForAction(c *echo.Context, tx pgx.Tx, member domain.TenantMembership, workspaceID domain.WorkspaceID, action authz.RepositoryAction) (workspaces.View, error) {
	ctx := c.Request().Context()
	view, err := workspaces.GetVisible(ctx, tx, member.TenantID, workspaceID, member.UserID, member.Role)
	if err != nil || !repositoryAuthorizationEnabled(c) || member.Role != domain.TenantRoleMember {
		return view, err
	}
	err = workspaces.CheckRepositoryAction(ctx, tx, member.UserID, view.Workspace, action)
	return view, err
}
