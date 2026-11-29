ALTER TABLE workload_agent_tasks
    ADD COLUMN IF NOT EXISTS source_type TEXT NOT NULL DEFAULT 'issue_comment',
    DROP CONSTRAINT IF EXISTS workload_agent_tasks_issue_number_check,
    DROP CONSTRAINT IF EXISTS workload_agent_tasks_comment_id_check,
    ADD CONSTRAINT workload_agent_tasks_source_identity_check CHECK (
        (source_type = 'issue_comment' AND issue_number > 0 AND comment_id > 0) OR
        (source_type = 'web' AND issue_number = 0 AND comment_id = 0)
    );
