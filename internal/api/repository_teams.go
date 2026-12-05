package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/authz"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/idgen"
	"github.com/mo3789530/hako/internal/store/audit"
	"github.com/mo3789530/hako/internal/store/transaction"
)

var errTeamNameConflict = errors.New("team name already in use")

type repositoryTeam struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func repositoryTeamAdmin(pool transaction.Beginner, handle func(*echo.Context, pgx.Tx, domain.TenantID, domain.UserID) (int, any, error)) echo.HandlerFunc {
	return func(c *echo.Context) error {
		user, ok := HakoUserFromContext(c)
		if !ok || pool == nil {
			return databaseUnavailable(c)
		}
		tenantID := domain.TenantID(c.Param("tenant_id"))
		type response struct {
			code int
			body any
		}
		result, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (response, error) {
			if _, err := authz.RequireTenantRole(ctx, tx, user.ID, tenantID, domain.TenantRoleOwner, domain.TenantRoleAdmin); err != nil {
				return response{}, err
			}
			code, body, err := handle(c, tx, tenantID, user.ID)
			return response{code, body}, err
		})
		switch {
		case errors.Is(err, authz.ErrTenantAccessDenied):
			return tenantNotFound(c)
		case errors.Is(err, pgx.ErrNoRows), errors.Is(err, authz.ErrRepositoryAccessDenied):
			return c.JSON(http.StatusNotFound, errorResponse{Error: errorBody{Code: "not_found", Message: "Team, member, or repository not found"}})
		case errors.Is(err, errTeamNameConflict):
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "team_name_conflict", Message: "Team name already exists"}})
		case err != nil:
			return databaseUnavailable(c)
		case result.code == http.StatusNoContent:
			return c.NoContent(result.code)
		default:
			return c.JSON(result.code, result.body)
		}
	}
}

func listRepositoryTeams(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, _ domain.UserID) (int, any, error) {
	rows, err := tx.Query(c.Request().Context(), `SELECT id, name FROM tenant_teams WHERE tenant_id=$1 ORDER BY name,id`, tenantID)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[repositoryTeam])
	return http.StatusOK, map[string]any{"items": items}, err
}

func registerRepositoryTeamRoutes(group *echo.Group, pool transaction.Beginner) {
	group.GET("", repositoryTeamAdmin(pool, listRepositoryTeams))
	group.POST("", writeRepositoryTeam(pool))
	group.PUT("/:team_id", writeRepositoryTeam(pool))
	group.DELETE("/:team_id", repositoryTeamAdmin(pool, deleteRepositoryTeam))
	group.GET("/:team_id/members", repositoryTeamAdmin(pool, listRepositoryTeamMembers))
	group.PUT("/:team_id/members/:user_id", repositoryTeamAdmin(pool, changeRepositoryTeamMember))
	group.DELETE("/:team_id/members/:user_id", repositoryTeamAdmin(pool, changeRepositoryTeamMember))
	group.GET("/:team_id/repositories", repositoryTeamAdmin(pool, listRepositoryTeamGrants))
	group.PUT("/:team_id/repositories/:installation_id/:repository_id", changeRepositoryTeamGrant(pool))
	group.DELETE("/:team_id/repositories/:installation_id/:repository_id", changeRepositoryTeamGrant(pool))
}

func writeRepositoryTeam(pool transaction.Beginner) echo.HandlerFunc {
	return func(c *echo.Context) error {
		var request struct {
			Name string `json:"name"`
		}
		if err := decodeJSONRequest(c, &request); err != nil {
			if isRequestTooLarge(err) {
				return requestTooLarge(c)
			}
			return invalidRepositoryTeamRequest(c)
		}
		name := strings.TrimSpace(request.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsAny(name, "\x00\r\n") {
			return invalidRepositoryTeamRequest(c)
		}
		id := c.Param("team_id")
		if c.Request().Method == http.MethodPost {
			var err error
			id, err = idgen.New("team_")
			if err != nil {
				return databaseUnavailable(c)
			}
		}
		return repositoryTeamAdmin(pool, func(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, actor domain.UserID) (int, any, error) {
			ctx := c.Request().Context()
			if c.Request().Method == http.MethodPut {
				return http.StatusNoContent, nil, renameRepositoryTeam(ctx, tx, tenantID, actor, id, name)
			}
			tag, err := tx.Exec(ctx, `INSERT INTO tenant_teams (tenant_id,id,name,created_at)
				VALUES ($1,$2,$3,$4) ON CONFLICT (tenant_id,name) DO NOTHING`, tenantID, id, name, time.Now().UTC())
			if err != nil {
				return 0, nil, err
			}
			if tag.RowsAffected() == 0 {
				return 0, nil, errTeamNameConflict
			}
			return http.StatusCreated, repositoryTeam{ID: id, Name: name}, auditRepositoryTeam(ctx, tx, tenantID, actor, id, "create", map[string]any{"name": name})
		})(c)
	}
}

func renameRepositoryTeam(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, actor domain.UserID, teamID, name string) error {
	var oldName string
	if err := tx.QueryRow(ctx, `SELECT name FROM tenant_teams WHERE tenant_id=$1 AND id=$2`, tenantID, teamID).Scan(&oldName); err != nil {
		return err
	}
	if oldName == name {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE tenant_teams SET name=$3 WHERE tenant_id=$1 AND id=$2`, tenantID, teamID, name)
	if err != nil {
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && constraint.Code == "23505" {
			return errTeamNameConflict
		}
		return err
	}
	if tag.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return auditRepositoryTeam(ctx, tx, tenantID, actor, teamID, "rename", map[string]any{"previous_name": oldName, "name": name})
}

func deleteRepositoryTeam(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, actor domain.UserID) (int, any, error) {
	ctx, teamID := c.Request().Context(), c.Param("team_id")
	if err := requireRepositoryTeam(ctx, tx, tenantID, teamID); err != nil {
		return 0, nil, err
	}
	grants, err := tx.Exec(ctx, `DELETE FROM tenant_repository_team_grants WHERE tenant_id=$1 AND team_id=$2`, tenantID, teamID)
	if err != nil {
		return 0, nil, err
	}
	members, err := tx.Exec(ctx, `DELETE FROM tenant_team_members WHERE tenant_id=$1 AND team_id=$2`, tenantID, teamID)
	if err != nil {
		return 0, nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM tenant_teams WHERE tenant_id=$1 AND id=$2`, tenantID, teamID)
	if err != nil || tag.RowsAffected() == 0 {
		return http.StatusNoContent, nil, err
	}
	return http.StatusNoContent, nil, auditRepositoryTeam(ctx, tx, tenantID, actor, teamID, "delete",
		map[string]any{"member_count": members.RowsAffected(), "grant_count": grants.RowsAffected()})
}

func invalidRepositoryTeamRequest(c *echo.Context) error {
	return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_request", Message: "Invalid team request"}})
}

func requireRepositoryTeam(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, teamID string) error {
	var id string
	return tx.QueryRow(ctx, `SELECT id FROM tenant_teams WHERE tenant_id=$1 AND id=$2`, tenantID, teamID).Scan(&id)
}

func listRepositoryTeamMembers(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, _ domain.UserID) (int, any, error) {
	ctx, teamID := c.Request().Context(), c.Param("team_id")
	if err := requireRepositoryTeam(ctx, tx, tenantID, teamID); err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT m.user_id FROM tenant_team_members m
		JOIN tenant_members t ON t.tenant_id=m.tenant_id AND t.user_id=m.user_id AND t.joined_at=m.membership_joined_at
		WHERE m.tenant_id=$1 AND m.team_id=$2 ORDER BY m.user_id`, tenantID, teamID)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[domain.UserID])
	return http.StatusOK, map[string]any{"items": items}, err
}

func changeRepositoryTeamMember(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, actor domain.UserID) (int, any, error) {
	ctx, teamID, target := c.Request().Context(), c.Param("team_id"), domain.UserID(c.Param("user_id"))
	if err := requireRepositoryTeam(ctx, tx, tenantID, teamID); err != nil {
		return 0, nil, err
	}
	details := map[string]any{"user_id": target}
	if c.Request().Method == http.MethodDelete {
		tag, err := tx.Exec(ctx, `DELETE FROM tenant_team_members WHERE tenant_id=$1 AND team_id=$2 AND user_id=$3`, tenantID, teamID, target)
		if err != nil || tag.RowsAffected() == 0 {
			return http.StatusNoContent, nil, err
		}
		return http.StatusNoContent, nil, auditRepositoryTeam(ctx, tx, tenantID, actor, teamID, "member.remove", details)
	}
	member, err := authz.RequireTenantMembership(ctx, tx, target, tenantID)
	if errors.Is(err, authz.ErrTenantAccessDenied) {
		return 0, nil, pgx.ErrNoRows
	}
	if err != nil {
		return 0, nil, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO tenant_team_members (tenant_id,team_id,user_id,membership_joined_at)
		VALUES ($1,$2,$3,$4) ON CONFLICT (tenant_id,team_id,user_id) DO UPDATE
		SET membership_joined_at=excluded.membership_joined_at
		WHERE tenant_team_members.membership_joined_at<>excluded.membership_joined_at`, tenantID, teamID, target, member.JoinedAt)
	if err != nil || tag.RowsAffected() == 0 {
		return http.StatusNoContent, nil, err
	}
	return http.StatusNoContent, nil, auditRepositoryTeam(ctx, tx, tenantID, actor, teamID, "member.add", details)
}

type repositoryTeamGrant struct {
	InstallationID int64                `json:"installation_id"`
	RepositoryID   int64                `json:"repository_id"`
	Role           authz.RepositoryRole `json:"role"`
}

func listRepositoryTeamGrants(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, _ domain.UserID) (int, any, error) {
	ctx, teamID := c.Request().Context(), c.Param("team_id")
	if err := requireRepositoryTeam(ctx, tx, tenantID, teamID); err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT g.installation_id,g.github_repository_id,g.role
		FROM tenant_repository_team_grants g
		JOIN github_app_installation_bindings b USING (tenant_id,installation_id)
		JOIN tenant_github_installations i USING (tenant_id,installation_id)
		WHERE g.tenant_id=$1 AND g.team_id=$2 AND b.bound_at=g.installation_bound_at
		AND i.status='active' AND i.suspended_at IS NULL ORDER BY g.installation_id,g.github_repository_id`, tenantID, teamID)
	if err != nil {
		return 0, nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[repositoryTeamGrant])
	return http.StatusOK, map[string]any{"items": items}, err
}

func changeRepositoryTeamGrant(pool transaction.Beginner) echo.HandlerFunc {
	return func(c *echo.Context) error {
		installationID, installErr := strconv.ParseInt(c.Param("installation_id"), 10, 64)
		repositoryID, repoErr := strconv.ParseInt(c.Param("repository_id"), 10, 64)
		if installErr != nil || repoErr != nil || installationID <= 0 || repositoryID <= 0 {
			return invalidRepositoryTeamRequest(c)
		}
		var request struct {
			Role authz.RepositoryRole `json:"role"`
		}
		if c.Request().Method == http.MethodPut {
			if err := decodeJSONRequest(c, &request); err != nil {
				if isRequestTooLarge(err) {
					return requestTooLarge(c)
				}
				return invalidRepositoryTeamRequest(c)
			}
			if !request.Role.Valid() {
				return invalidRepositoryTeamRequest(c)
			}
		}
		return repositoryTeamAdmin(pool, func(c *echo.Context, tx pgx.Tx, tenantID domain.TenantID, actor domain.UserID) (int, any, error) {
			ctx, teamID := c.Request().Context(), c.Param("team_id")
			if err := requireRepositoryTeam(ctx, tx, tenantID, teamID); err != nil {
				return 0, nil, err
			}
			key := authz.RepositoryKey{TenantID: tenantID, InstallationID: installationID, RepositoryID: repositoryID}
			return http.StatusNoContent, nil, storeRepositoryTeamGrant(ctx, tx, key, teamID, actor, request.Role)
		})(c)
	}
}

func storeRepositoryTeamGrant(ctx context.Context, tx pgx.Tx, key authz.RepositoryKey, teamID string, actor domain.UserID, role authz.RepositoryRole) error {
	details := map[string]any{"installation_id": key.InstallationID, "repository_id": key.RepositoryID, "role": role}
	if role == "" {
		tag, err := tx.Exec(ctx, `DELETE FROM tenant_repository_team_grants WHERE tenant_id=$1 AND installation_id=$2 AND github_repository_id=$3 AND team_id=$4`,
			key.TenantID, key.InstallationID, key.RepositoryID, teamID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return auditRepositoryTeam(ctx, tx, key.TenantID, actor, teamID, "grant.remove", details)
	}
	boundAt, err := authz.ActiveRepositoryBinding(ctx, tx, key)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO tenant_repository_team_grants (tenant_id,installation_id,github_repository_id,team_id,role,installation_bound_at)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (tenant_id,installation_id,github_repository_id,team_id) DO UPDATE
		SET role=excluded.role,installation_bound_at=excluded.installation_bound_at
		WHERE tenant_repository_team_grants.role<>excluded.role OR tenant_repository_team_grants.installation_bound_at<>excluded.installation_bound_at`,
		key.TenantID, key.InstallationID, key.RepositoryID, teamID, role, boundAt)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return auditRepositoryTeam(ctx, tx, key.TenantID, actor, teamID, "grant.set", details)
}

func auditRepositoryTeam(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, actor domain.UserID, teamID, action string, details map[string]any) error {
	payload, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return audit.Append(ctx, tx, audit.Event{TenantID: tenantID, ActorID: actor, Action: "tenant.repository_team." + action,
		TargetType: "repository_team", TargetID: teamID, Details: payload})
}
