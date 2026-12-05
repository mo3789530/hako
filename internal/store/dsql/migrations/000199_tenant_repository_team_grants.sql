CREATE TABLE IF NOT EXISTS tenant_repository_team_grants (
    tenant_id TEXT NOT NULL,
    installation_id BIGINT NOT NULL CHECK (installation_id > 0),
    github_repository_id BIGINT NOT NULL CHECK (github_repository_id > 0),
    team_id TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('viewer', 'operator')),
    installation_bound_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, installation_id, github_repository_id, team_id),
    FOREIGN KEY (tenant_id, team_id) REFERENCES tenant_teams(tenant_id, id),
    FOREIGN KEY (tenant_id, installation_id, github_repository_id)
        REFERENCES tenant_github_repositories(tenant_id, installation_id, github_repository_id)
)
