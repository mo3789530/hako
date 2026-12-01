CREATE TABLE workload_subprocess_approval_decisions (
    tenant_id TEXT NOT NULL,
    workload_run_id TEXT NOT NULL,
    approval_id TEXT NOT NULL CHECK (approval_id ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$'),
    snapshot_revision BIGINT NOT NULL CHECK (snapshot_revision > 0),
    decision TEXT NOT NULL CHECK (decision IN ('approve', 'reject')),
    approver_user_id TEXT NOT NULL REFERENCES users(id),
    decided_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tenant_id, workload_run_id, approval_id),
    FOREIGN KEY (tenant_id, workload_run_id) REFERENCES workload_runs(tenant_id, id)
);
