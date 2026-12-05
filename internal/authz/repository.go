package authz

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
)

var (
	ErrRepositoryAccessDenied = errors.New("repository access denied")
	ErrRepositoryActionDenied = errors.New("repository action denied")
)

type RepositoryKey struct {
	TenantID       domain.TenantID
	InstallationID int64
	RepositoryID   int64
}

type RepositoryRole string

const (
	RepositoryViewer   RepositoryRole = "viewer"
	RepositoryOperator RepositoryRole = "operator"
)

func (r RepositoryRole) Valid() bool {
	return r == RepositoryViewer || r == RepositoryOperator
}

type RepositoryAction string

const (
	RepositoryRead   RepositoryAction = "read"
	RepositoryRun    RepositoryAction = "run"
	RepositoryManage RepositoryAction = "manage"
)

// RepositoryGrantsSQL returns current direct and team grants for the tenant
// and user supplied as $1 and $2. Callers check tenant roles and use the
// returned installation and repository IDs together.
const RepositoryGrantsSQL = `
WITH current_grant AS (
	SELECT tenant_id, installation_id, github_repository_id, user_id, role, membership_joined_at, installation_bound_at
	FROM tenant_repository_members WHERE tenant_id=$1 AND user_id=$2
	UNION ALL
	SELECT g.tenant_id, g.installation_id, g.github_repository_id, m.user_id, g.role, m.membership_joined_at, g.installation_bound_at
	FROM tenant_repository_team_grants g
	JOIN tenant_team_members m ON m.tenant_id=g.tenant_id AND m.team_id=g.team_id
	WHERE g.tenant_id=$1 AND m.user_id=$2
)
SELECT g.installation_id, g.github_repository_id, g.role FROM current_grant g
JOIN tenant_members m ON m.tenant_id=g.tenant_id AND m.user_id=g.user_id AND m.joined_at=g.membership_joined_at
JOIN tenant_github_repositories r ON r.tenant_id=g.tenant_id AND r.installation_id=g.installation_id AND r.github_repository_id=g.github_repository_id
JOIN github_app_installation_bindings b ON b.tenant_id=g.tenant_id AND b.installation_id=g.installation_id
JOIN tenant_github_installations i ON i.tenant_id=g.tenant_id AND i.installation_id=g.installation_id
WHERE b.bound_at=g.installation_bound_at AND i.status='active' AND i.suspended_at IS NULL`

// ActiveRepositoryBinding returns the binding timestamp used to invalidate grants
// if an installation is rebound. Use the same transaction for subsequent access.
func ActiveRepositoryBinding(ctx context.Context, tx pgx.Tx, key RepositoryKey) (time.Time, error) {
	var boundAt time.Time
	err := tx.QueryRow(ctx, `SELECT b.bound_at FROM tenant_github_repositories r
		JOIN github_app_installation_bindings b USING (tenant_id, installation_id)
		JOIN tenant_github_installations i USING (tenant_id, installation_id)
		WHERE r.tenant_id=$1 AND r.installation_id=$2 AND r.github_repository_id=$3
		AND i.status='active' AND i.suspended_at IS NULL`, key.TenantID, key.InstallationID, key.RepositoryID).Scan(&boundAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrRepositoryAccessDenied
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("load active repository binding: %w", err)
	}
	return boundAt, nil
}

// RequireRepositoryAction checks the complete repository identity and current
// Tenant membership in the transaction used by the caller.
func RequireRepositoryAction(ctx context.Context, tx pgx.Tx, userID domain.UserID, key RepositoryKey, action RepositoryAction) error {
	if action != RepositoryRead && action != RepositoryRun && action != RepositoryManage {
		return ErrRepositoryActionDenied
	}
	member, err := RequireTenantMembership(ctx, tx, userID, key.TenantID)
	if err != nil {
		return err
	}
	if member.Role == domain.TenantRoleOwner || member.Role == domain.TenantRoleAdmin {
		_, err := ActiveRepositoryBinding(ctx, tx, key)
		return err
	}
	var role RepositoryRole
	err = tx.QueryRow(ctx, `SELECT role FROM (`+RepositoryGrantsSQL+`) grants
		WHERE installation_id=$3 AND github_repository_id=$4
		ORDER BY CASE role WHEN 'operator' THEN 0 ELSE 1 END LIMIT 1`,
		key.TenantID, userID, key.InstallationID, key.RepositoryID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRepositoryAccessDenied
	}
	if err != nil {
		return fmt.Errorf("load repository grant: %w", err)
	}
	if !role.Valid() {
		return ErrRepositoryAccessDenied
	}
	if action == RepositoryRead || (action == RepositoryRun && role == RepositoryOperator) {
		return nil
	}
	return ErrRepositoryActionDenied
}
