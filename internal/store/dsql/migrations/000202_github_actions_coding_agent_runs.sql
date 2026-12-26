ALTER TABLE workload_agent_tasks
    ALTER COLUMN requested_by DROP NOT NULL,
    DROP CONSTRAINT IF EXISTS workload_agent_tasks_source_identity_check,
    ADD CONSTRAINT workload_agent_tasks_source_identity_check CHECK (
        (source_type = 'issue_comment' AND requested_by IS NOT NULL AND issue_number > 0 AND comment_id > 0) OR
        (source_type = 'web' AND requested_by IS NOT NULL AND issue_number = 0 AND comment_id = 0) OR
        (source_type = 'github_actions' AND requested_by IS NULL AND issue_number = 0 AND comment_id = 0)
    );

ALTER TABLE workload_runs
    DROP CONSTRAINT IF EXISTS workload_runs_trigger_pair_check,
    ADD CONSTRAINT workload_runs_trigger_pair_check CHECK (
        (trigger_event = '' AND trigger_branch = '') OR
        (trigger_event IN ('push', 'pull_request', 'issue_comment', 'web', 'github_actions') AND trigger_branch <> '')
    );
