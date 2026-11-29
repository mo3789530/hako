ALTER TABLE workload_runs
    ADD COLUMN IF NOT EXISTS subprocess_type TEXT NOT NULL DEFAULT 'direct',
    ADD COLUMN IF NOT EXISTS subprocess_version TEXT NOT NULL DEFAULT '1',
    ADD COLUMN IF NOT EXISTS checkpoint_ref TEXT,
    ADD COLUMN IF NOT EXISTS checkpoint_attempt_id TEXT,
    ADD COLUMN IF NOT EXISTS checkpoint_generation BIGINT,
    ADD COLUMN IF NOT EXISTS checkpoint_lease_owner TEXT,
    ADD COLUMN IF NOT EXISTS checkpoint_lease_expires_at TIMESTAMPTZ,
    ADD CONSTRAINT workload_runs_subprocess_type_check
        CHECK (subprocess_type IN ('direct', 'speckit')),
    ADD CONSTRAINT workload_runs_checkpoint_reference_check
        CHECK ((checkpoint_ref IS NULL AND checkpoint_attempt_id IS NULL AND checkpoint_generation IS NULL)
            OR (checkpoint_ref IS NOT NULL AND checkpoint_attempt_id IS NOT NULL AND checkpoint_generation > 0)),
    ADD CONSTRAINT workload_runs_checkpoint_lease_check
        CHECK ((checkpoint_lease_owner IS NULL) = (checkpoint_lease_expires_at IS NULL));
