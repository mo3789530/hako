package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/idgen"
)

var (
	ErrSubprocessApprovalConflict = errors.New("Subprocess approval decision conflicts with current Run state")
	approvalDecisionIDPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
)

type SubprocessApprovalDecisionInput struct {
	TenantID           domain.TenantID
	RunID              domain.WorkloadRunID
	ApprovalID         string
	SnapshotRevision   int64
	SnapshotRef        string
	SnapshotAttempt    string
	SnapshotGeneration int64
	RunRevision        int64
	Decision           string
	ApproverUserID     domain.UserID
	Now                time.Time
}

type SubprocessApprovalDecisionResult struct {
	Run       domain.WorkloadRun
	Duplicate bool
}

// DecideSubprocessApproval records an idempotent human decision, transitions
// the paused Run back to queued, and creates the resume event atomically. The
// outbox consumer, not this API transaction, starts a new Runtime attempt.
func DecideSubprocessApproval(ctx context.Context, tx pgx.Tx, input SubprocessApprovalDecisionInput) (SubprocessApprovalDecisionResult, error) {
	if tx == nil || ctx == nil || input.TenantID == "" || input.RunID == "" ||
		!approvalDecisionIDPattern.MatchString(input.ApprovalID) || input.SnapshotRevision < 1 || input.SnapshotRef == "" ||
		input.SnapshotAttempt == "" || input.SnapshotGeneration < 1 || input.RunRevision < 1 ||
		(input.Decision != "approve" && input.Decision != "reject") || input.ApproverUserID == "" || input.Now.IsZero() {
		return SubprocessApprovalDecisionResult{}, ErrSubprocessApprovalConflict
	}
	var previousDecision string
	var previousRevision int64
	err := tx.QueryRow(ctx, `SELECT decision,snapshot_revision FROM workload_subprocess_approval_decisions
		WHERE tenant_id=$1 AND workload_run_id=$2 AND approval_id=$3 FOR UPDATE`,
		input.TenantID, input.RunID, input.ApprovalID).Scan(&previousDecision, &previousRevision)
	if err == nil {
		if previousDecision != input.Decision || previousRevision != input.SnapshotRevision {
			return SubprocessApprovalDecisionResult{}, ErrSubprocessApprovalConflict
		}
		run, getErr := Get(ctx, tx, input.TenantID, input.RunID)
		if getErr != nil {
			return SubprocessApprovalDecisionResult{}, getErr
		}
		return SubprocessApprovalDecisionResult{Run: run, Duplicate: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return SubprocessApprovalDecisionResult{}, fmt.Errorf("load prior Subprocess approval decision: %w", err)
	}
	run, err := Get(ctx, tx, input.TenantID, input.RunID)
	if err != nil {
		return SubprocessApprovalDecisionResult{}, err
	}
	if run.Revision != input.RunRevision || run.State != domain.WorkloadWaitingApproval || run.Kind != domain.WorkloadAgent ||
		run.SubprocessType != "speckit" || run.SubprocessStateRevision != input.SnapshotRevision ||
		run.SubprocessStateRef != input.SnapshotRef || run.SubprocessStateAttemptID != input.SnapshotAttempt ||
		run.SubprocessStateGeneration != input.SnapshotGeneration || run.CheckpointRef == "" ||
		run.CheckpointAttemptID != input.SnapshotAttempt || run.CheckpointGeneration != input.SnapshotGeneration ||
		run.DesiredState != domain.WorkloadDesiredRunning {
		return SubprocessApprovalDecisionResult{}, ErrSubprocessApprovalConflict
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workload_subprocess_approval_decisions
		(tenant_id,workload_run_id,approval_id,snapshot_revision,decision,approver_user_id,decided_at)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, input.TenantID, input.RunID, input.ApprovalID, input.SnapshotRevision,
		input.Decision, input.ApproverUserID, input.Now.UTC()); err != nil {
		return SubprocessApprovalDecisionResult{}, fmt.Errorf("persist Subprocess approval decision: %w", err)
	}
	queued, err := Transition(ctx, tx, TransitionInput{TenantID: input.TenantID, RunID: input.RunID,
		ExpectedRevision: input.RunRevision, NextState: domain.WorkloadQueued, OccurredAt: input.Now.UTC()})
	if err != nil {
		return SubprocessApprovalDecisionResult{}, ErrSubprocessApprovalConflict
	}
	// The durable decision is the authority in DSQL. The Scheduler receives
	// only its normal Run identity envelope and creates a fresh attempt; it must
	// never trust an approval value copied into a queue message.
	payload, err := json.Marshal(struct {
		SchemaVersion int                  `json:"schema_version"`
		TenantID      domain.TenantID      `json:"tenant_id"`
		WorkloadRunID domain.WorkloadRunID `json:"workload_run_id"`
		CorrelationID string               `json:"correlation_id,omitempty"`
	}{1, input.TenantID, input.RunID, queued.CorrelationID})
	if err != nil {
		return SubprocessApprovalDecisionResult{}, err
	}
	eventID, err := idgen.New("evt_")
	if err != nil {
		return SubprocessApprovalDecisionResult{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload_json,created_at,published_at,attempt)
		VALUES($1,'workload_run',$2,'workload_run.schedule_requested',$3,$4,NULL,0)`,
		eventID, input.RunID, string(payload), input.Now.UTC()); err != nil {
		return SubprocessApprovalDecisionResult{}, fmt.Errorf("enqueue Subprocess resume decision: %w", err)
	}
	return SubprocessApprovalDecisionResult{Run: queued}, nil
}
