package workloads

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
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

// PausedProcessAdoption atomically adopts both durable Spec Kit state objects
// and moves the active Agent Run into waiting_approval. The Runtime may be
// stopped only after this transaction succeeds.
type PausedProcessAdoption struct {
	Checkpoint        CheckpointAdoption
	SnapshotRevision  int64
	SnapshotReference string
}

var ErrCheckpointConflict = errors.New("Workload Checkpoint adoption conflicts with current Run")

var (
	subprocessSnapshotRefID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	subprocessSnapshotRefDigest   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	checkpointReferenceGeneration = regexp.MustCompile(`^generation-[0-9]{3,}$`)
)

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

// AdoptPausedProcess is the single DSQL fence for a Spec Kit approval pause.
// Both immutable objects must already be saved and verified by their stores.
// The checkpoint and progress snapshot must identify the same active attempt,
// then the Run transitions to waiting_approval in this transaction.
func AdoptPausedProcess(ctx context.Context, tx pgx.Tx, input PausedProcessAdoption) error {
	checkpoint := input.Checkpoint
	if tx == nil || ctx == nil || checkpoint.TenantID == "" || checkpoint.RunID == "" || checkpoint.Revision < 1 ||
		checkpoint.AttemptID == "" || checkpoint.Generation < 1 || checkpoint.Reference == "" || checkpoint.LeaseOwner == "" ||
		checkpoint.Now.IsZero() || checkpoint.SubprocessType != "speckit" || checkpoint.SubprocessVersion != "1" || input.SnapshotRevision < 1 {
		return ErrCheckpointConflict
	}
	checkpointRef, err := decodeCheckpointReference(checkpoint.Reference)
	if err != nil || checkpointRef.TenantID != string(checkpoint.TenantID) || checkpointRef.RunID != string(checkpoint.RunID) ||
		checkpointRef.AttemptID != checkpoint.AttemptID || checkpointRef.Generation != fmt.Sprintf("generation-%03d", checkpoint.Generation) {
		return ErrCheckpointConflict
	}
	snapshotRef, err := validateSubprocessSnapshotReference(input.SnapshotReference)
	if err != nil || snapshotRef.TenantID != string(checkpoint.TenantID) || snapshotRef.RunID != string(checkpoint.RunID) ||
		snapshotRef.AttemptID != checkpoint.AttemptID || snapshotRef.Generation != checkpoint.Generation || snapshotRef.Revision != input.SnapshotRevision ||
		snapshotRef.SubprocessType != checkpoint.SubprocessType {
		return ErrCheckpointConflict
	}
	var attemptID string
	var generation int64
	var subprocessType string
	err = tx.QueryRow(ctx, `SELECT a.id,a.generation,r.subprocess_type FROM workload_run_attempts a
		JOIN workload_runs r ON r.tenant_id=a.tenant_id AND r.id=a.workload_run_id
		WHERE a.tenant_id=$1 AND a.workload_run_id=$2 AND r.revision=$3 AND r.desired_state='running'
		AND r.state='running' AND r.kind='agent' AND r.subprocess_type='speckit'
		AND a.state IN ('accepted','running') AND r.checkpoint_lease_owner=$4 AND r.checkpoint_lease_expires_at>$5
		AND NOT EXISTS (SELECT 1 FROM workload_run_attempts newer WHERE newer.tenant_id=a.tenant_id
		AND newer.workload_run_id=a.workload_run_id AND newer.generation>a.generation)`,
		checkpoint.TenantID, checkpoint.RunID, checkpoint.Revision, checkpoint.LeaseOwner, checkpoint.Now.UTC()).
		Scan(&attemptID, &generation, &subprocessType)
	if err != nil || attemptID != checkpoint.AttemptID || generation != checkpoint.Generation || subprocessType != "speckit" {
		return ErrCheckpointConflict
	}
	updated, err := tx.Exec(ctx, `UPDATE workload_runs SET checkpoint_ref=$1,checkpoint_attempt_id=$2,checkpoint_generation=$3,
		subprocess_state_ref=$4,subprocess_state_revision=$5,subprocess_state_attempt_id=$2,subprocess_state_generation=$3,
		checkpoint_lease_owner=NULL,checkpoint_lease_expires_at=NULL,revision=revision+1,updated_at=$6
		WHERE tenant_id=$7 AND id=$8 AND revision=$9 AND desired_state='running' AND state='running'
		AND kind='agent' AND subprocess_type='speckit' AND checkpoint_lease_owner=$10 AND checkpoint_lease_expires_at>$6
		AND (subprocess_state_revision IS NULL OR subprocess_state_revision<$5)`,
		checkpoint.Reference, checkpoint.AttemptID, checkpoint.Generation, input.SnapshotReference, input.SnapshotRevision,
		checkpoint.Now.UTC(), checkpoint.TenantID, checkpoint.RunID, checkpoint.Revision, checkpoint.LeaseOwner)
	if err != nil || updated.RowsAffected() != 1 {
		return ErrCheckpointConflict
	}
	_, err = Transition(ctx, tx, TransitionInput{TenantID: checkpoint.TenantID, RunID: checkpoint.RunID,
		ExpectedRevision: checkpoint.Revision + 1, NextState: domain.WorkloadWaitingApproval, OccurredAt: checkpoint.Now.UTC()})
	if err != nil {
		return ErrCheckpointConflict
	}
	return nil
}

type checkpointReference struct {
	TenantID       string `json:"tenant_id"`
	RunID          string `json:"run_id"`
	AttemptID      string `json:"attempt_id"`
	Generation     string `json:"generation"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

func decodeCheckpointReference(encoded string) (checkpointReference, error) {
	var ref checkpointReference
	if len(encoded) == 0 || len(encoded) > 4096 {
		return ref, ErrCheckpointConflict
	}
	decoder := json.NewDecoder(bytes.NewBufferString(encoded))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&ref) != nil || decoder.Decode(new(any)) != io.EOF ||
		!subprocessSnapshotRefID.MatchString(ref.TenantID) || !subprocessSnapshotRefID.MatchString(ref.RunID) ||
		!subprocessSnapshotRefID.MatchString(ref.AttemptID) || !checkpointReferenceGeneration.MatchString(ref.Generation) ||
		!subprocessSnapshotRefDigest.MatchString(ref.ManifestSHA256) {
		return checkpointReference{}, ErrCheckpointConflict
	}
	return ref, nil
}

type SubprocessSnapshotAdoption struct {
	TenantID         domain.TenantID
	RunID            domain.WorkloadRunID
	RunRevision      int64
	SnapshotRevision int64
	AttemptID        string
	Generation       int64
	Reference        string
	LeaseOwner       string
	Now              time.Time
}

// AdoptSubprocessSnapshot makes an immutable S3/Filesystem snapshot visible
// only after it is written and validated. The DSQL revision, latest active
// attempt and existing checkpoint lease fence adoption; the outbox notification
// is committed atomically with the new reference.
func AdoptSubprocessSnapshot(ctx context.Context, tx pgx.Tx, input SubprocessSnapshotAdoption) error {
	if tx == nil || ctx == nil || input.TenantID == "" || input.RunID == "" || input.RunRevision < 1 || input.SnapshotRevision < 1 ||
		input.AttemptID == "" || input.Generation < 1 || input.Reference == "" || input.LeaseOwner == "" || input.Now.IsZero() {
		return ErrCheckpointConflict
	}
	ref, err := validateSubprocessSnapshotReference(input.Reference)
	if err != nil || ref.TenantID != string(input.TenantID) || ref.RunID != string(input.RunID) || ref.AttemptID != input.AttemptID ||
		ref.Generation != input.Generation || ref.Revision != input.SnapshotRevision {
		return ErrCheckpointConflict
	}
	var currentAttempt string
	var currentGeneration int64
	var currentSubprocessType string
	err = tx.QueryRow(ctx, `SELECT a.id,a.generation,r.subprocess_type FROM workload_run_attempts a
		JOIN workload_runs r ON r.tenant_id=a.tenant_id AND r.id=a.workload_run_id
		WHERE a.tenant_id=$1 AND a.workload_run_id=$2 AND r.revision=$3 AND r.desired_state='running'
		AND r.state IN ('provisioning','running') AND a.state IN ('accepted','running')
		AND r.checkpoint_lease_owner=$4 AND r.checkpoint_lease_expires_at>$5
		AND NOT EXISTS (SELECT 1 FROM workload_run_attempts newer WHERE newer.tenant_id=a.tenant_id
		AND newer.workload_run_id=a.workload_run_id AND newer.generation>a.generation)`,
		input.TenantID, input.RunID, input.RunRevision, input.LeaseOwner, input.Now.UTC()).Scan(&currentAttempt, &currentGeneration, &currentSubprocessType)
	if err != nil || currentAttempt != input.AttemptID || currentGeneration != input.Generation || currentSubprocessType != ref.SubprocessType {
		return ErrCheckpointConflict
	}
	updated, err := tx.Exec(ctx, `UPDATE workload_runs SET subprocess_state_ref=$1,subprocess_state_revision=$2,
		subprocess_state_attempt_id=$3,subprocess_state_generation=$4,checkpoint_lease_owner=NULL,
		checkpoint_lease_expires_at=NULL,revision=revision+1,updated_at=$5
		WHERE tenant_id=$6 AND id=$7 AND revision=$8 AND desired_state='running' AND state IN ('provisioning','running')
		AND checkpoint_lease_owner=$9 AND checkpoint_lease_expires_at>$5
		AND (subprocess_state_revision IS NULL OR subprocess_state_revision<$2)`,
		input.Reference, input.SnapshotRevision, input.AttemptID, input.Generation, input.Now.UTC(), input.TenantID,
		input.RunID, input.RunRevision, input.LeaseOwner)
	if err != nil || updated.RowsAffected() != 1 {
		return ErrCheckpointConflict
	}
	payload, err := json.Marshal(struct {
		SchemaVersion    int                  `json:"schema_version"`
		TenantID         domain.TenantID      `json:"tenant_id"`
		WorkloadRunID    domain.WorkloadRunID `json:"workload_run_id"`
		AttemptID        string               `json:"attempt_id"`
		Generation       int64                `json:"generation"`
		SnapshotRevision int64                `json:"snapshot_revision"`
		SnapshotSHA256   string               `json:"snapshot_sha256"`
	}{1, input.TenantID, input.RunID, input.AttemptID, input.Generation, input.SnapshotRevision, ref.SHA256})
	if err != nil {
		return err
	}
	eventID, err := idgen.New("evt_")
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox_events(id,aggregate_type,aggregate_id,event_type,payload_json,created_at,published_at,attempt)
		VALUES($1,'workload_run',$2,'workload_run.subprocess_state_adopted',$3,$4,NULL,0)`,
		eventID, input.RunID, string(payload), input.Now.UTC()); err != nil {
		return fmt.Errorf("enqueue adopted Subprocess state: %w", err)
	}
	return nil
}

type subprocessSnapshotReference struct {
	TenantID       string `json:"tenant_id"`
	RunID          string `json:"run_id"`
	AttemptID      string `json:"attempt_id"`
	SubprocessType string `json:"subprocess_type"`
	Generation     int64  `json:"generation"`
	Revision       int64  `json:"revision"`
	SHA256         string `json:"sha256"`
}

func validateSubprocessSnapshotReference(encoded string) (subprocessSnapshotReference, error) {
	var ref subprocessSnapshotReference
	if len(encoded) == 0 || len(encoded) > 4096 {
		return ref, ErrCheckpointConflict
	}
	decoder := json.NewDecoder(bytes.NewBufferString(encoded))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&ref) != nil || decoder.Decode(new(any)) != io.EOF ||
		!subprocessSnapshotRefID.MatchString(ref.TenantID) || !subprocessSnapshotRefID.MatchString(ref.RunID) ||
		!subprocessSnapshotRefID.MatchString(ref.AttemptID) || (ref.SubprocessType != "direct" && ref.SubprocessType != "speckit") ||
		ref.Generation < 1 || ref.Revision < 1 || !subprocessSnapshotRefDigest.MatchString(ref.SHA256) {
		return subprocessSnapshotReference{}, ErrCheckpointConflict
	}
	if _, err := hex.DecodeString(ref.SHA256); err != nil {
		return subprocessSnapshotReference{}, ErrCheckpointConflict
	}
	return ref, nil
}
