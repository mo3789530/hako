ALTER TABLE workload_runs
    DROP CONSTRAINT IF EXISTS workload_runs_state_check,
    ADD CONSTRAINT workload_runs_state_check
    CHECK (state IN ('pending', 'queued', 'provisioning', 'running', 'waiting_approval', 'succeeded', 'failed', 'cancelled', 'timed_out'));
