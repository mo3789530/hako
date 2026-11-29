ALTER TABLE workload_runs
    ADD COLUMN IF NOT EXISTS subprocess_state_ref TEXT,
    ADD COLUMN IF NOT EXISTS subprocess_state_revision BIGINT,
    ADD COLUMN IF NOT EXISTS subprocess_state_attempt_id TEXT,
    ADD COLUMN IF NOT EXISTS subprocess_state_generation BIGINT,
    ADD CONSTRAINT workload_runs_subprocess_state_reference_check
        CHECK ((subprocess_state_ref IS NULL AND subprocess_state_revision IS NULL
                AND subprocess_state_attempt_id IS NULL AND subprocess_state_generation IS NULL)
            OR (subprocess_state_ref IS NOT NULL AND subprocess_state_revision > 0
                AND subprocess_state_attempt_id IS NOT NULL AND subprocess_state_generation > 0));
