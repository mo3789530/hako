CREATE TABLE IF NOT EXISTS tenant_team_members (
    tenant_id TEXT NOT NULL,
    team_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    membership_joined_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, team_id, user_id),
    FOREIGN KEY (tenant_id, team_id) REFERENCES tenant_teams(tenant_id, id)
)
