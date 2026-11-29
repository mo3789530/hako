package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/idgen"
)

type CheckpointAdoption struct {
	TenantID          domain.TenantID
	RunID             domain.WorkloadRunID
	Revision          int64
	AttemptID         string
	Generation        int64
	Reference         string
	LeaseOwner        string
	SubprocessType    string
	SubprocessVersion string
	Now               time.Time
}

var ErrCheckpointConflict = errors.New("Workload Checkpoint adoption conflicts with current Run")

func ClaimCheckpointLease(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, runID domain.WorkloadRunID,
	attemptID, owner string, generation, expectedRevision int64, now time.Time, ttl time.Duration) (int64, error) {
	if tx == nil || ctx == nil || tenantID == "" || runID == "" || attemptID == "" || owner == "" ||
		generation < 1 || expectedRevision < 1 || now.IsZero() || ttl < 5*time.Second || ttl > 30*time.Minute {
		return 0, ErrCheckpointConflict
	}
	var active bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workload_run_attempts a JOIN workload_runs r
		ON r.tenant_id=a.tenant_id AND r.id=a.workload_run_id WHERE a.tenant_id=$1 AND a.workload_run_id=$2
		AND a.id=$3 AND a.generation=$4 AND a.state IN ('accepted','running') AND r.revision=$5
		AND r.desired_state='running' AND r.state IN ('provisioning','running')
		AND NOT EXISTS (SELECT 1 FROM workload_run_attempts newer WHERE newer.tenant_id=a.tenant_id
		AND newer.workload_run_id=a.workload_run_id AND newer.generation>a.generation))`, tenantID, runID, attemptID, generation, expectedRevision).Scan(&active)
	if err != nil || !active {
		return 0, ErrCheckpointConflict
	}
	var revision int64
	err = tx.QueryRow(ctx, `UPDATE workload_runs SET checkpoint_lease_owner=$1,checkpoint_lease_expires_at=$2,
		revision=revision+1,updated_at=$3 WHERE tenant_id=$4 AND id=$5 AND revision=$6
		AND (checkpoint_lease_expires_at IS NULL OR checkpoint_lease_expires_at<=$3 OR checkpoint_lease_owner=$1)
		RETURNING revision`, owner, now.UTC().Add(ttl), now.UTC(), tenantID, runID, expectedRevision).Scan(&revision)
	if err != nil {
		return 0, ErrCheckpointConflict
	}
	return revision, nil
}

// AdoptCheckpoint atomically fences a checkpoint against the Run revision and
// latest active attempt, then writes the next-work event in the same transaction.
func AdoptCheckpoint(ctx context.Context, tx pgx.Tx, input CheckpointAdoption) error {
	if tx == nil || ctx == nil || input.TenantID == "" || input.RunID == "" || input.Revision < 1 ||
		input.AttemptID == "" || input.Generation < 1 || input.Reference == "" || input.LeaseOwner == "" || input.Now.IsZero() ||
		(input.SubprocessType != "direct" && input.SubprocessType != "speckit") || input.SubprocessVersion == "" {
		return ErrCheckpointConflict
	}
	var currentAttempt string
	var currentGeneration int64
	err := tx.QueryRow(ctx, `SELECT a.id,a.generation FROM workload_run_attempts a
		JOIN workload_runs r ON r.tenant_id=a.tenant_id AND r.id=a.workload_run_id
		WHERE a.tenant_id=$1 AND a.workload_run_id=$2 AND r.revision=$3 AND r.desired_state='running'
		AND r.state IN ('provisioning','running') AND a.state IN ('accepted','running')
		AND r.checkpoint_lease_owner=$4 AND r.checkpoint_lease_expires_at>$5
		AND NOT EXISTS (SELECT 1 FROM workload_run_attempts newer WHERE newer.tenant_id=a.tenant_id
		AND newer.workload_run_id=a.workload_run_id AND newer.generation>a.generation)
		`, input.TenantID, input.RunID, input.Revision, input.LeaseOwner, input.Now.UTC()).Scan(&currentAttempt, &currentGeneration)
	if err != nil || currentAttempt != input.AttemptID || currentGeneration != input.Generation {
		return ErrCheckpointConflict
	}
	updated, err := tx.Exec(ctx, `UPDATE workload_runs SET checkpoint_ref=$1,checkpoint_attempt_id=$2,
		checkpoint_generation=$3,subprocess_type=$4,subprocess_version=$5,checkpoint_lease_owner=NULL,
		checkpoint_lease_expires_at=NULL,revision=revision+1,updated_at=$6
		WHERE tenant_id=$7 AND id=$8 AND revision=$9 AND desired_state='running' AND state IN ('provisioning','running')
		AND checkpoint_lease_owner=$10 AND checkpoint_lease_expires_at>$6`,
		input.Reference, input.AttemptID, input.Generation, input.SubprocessType, input.SubprocessVersion,
		input.Now.UTC(), input.TenantID, input.RunID, input.Revision, input.LeaseOwner)
	if err != nil || updated.RowsAffected() != 1 {
		return ErrCheckpointConflict
	}
	payload, err := json.Marshal(struct {
		SchemaVersion int                  `json:"schema_version"`
		TenantID      domain.TenantID      `json:"tenant_id"`
		WorkloadRunID domain.WorkloadRunID `json:"workload_run_id"`
		AttemptID     string               `json:"attempt_id"`
		Generation    int64                `json:"generation"`
		CheckpointRef string               `json:"checkpoint_ref"`
	}{1, input.TenantID, input.RunID, input.AttemptID, input.Generation, input.Reference})
	if err != nil {
		return err
	}
	eventID, err := idgen.New("evt_")
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload_json,created_at,published_at,attempt)
		VALUES($1,'workload_run',$2,'workload_run.checkpoint_adopted',$3,$4,NULL,0)`, eventID, input.RunID, string(payload), input.Now.UTC()); err != nil {
		return fmt.Errorf("enqueue adopted Workload Checkpoint: %w", err)
	}
	return nil
}
