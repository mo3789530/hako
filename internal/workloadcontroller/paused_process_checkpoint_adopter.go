package workloadcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

var ErrPausedProcessCheckpointAdoption = errors.New("paused Spec Kit checkpoint could not be safely adopted")

// PausedProcessCheckpointAdopter stores both immutable objects before one
// fenced DSQL transaction adopts them and transitions the Run to approval
// waiting. Objects left behind by a failed transaction are unreferenced and
// can be reclaimed by the storage retention process.
type PausedProcessCheckpointAdopter struct {
	Pool        transaction.Beginner
	Policy      transaction.Policy
	Checkpoints workloadagentcore.CheckpointStore
	Snapshots   workloadagentcore.SubprocessSnapshotStore
	Now         func() time.Time
}

func (a *PausedProcessCheckpointAdopter) SaveAndAdopt(ctx context.Context,
	checkpoint workloadagentcore.SaveCheckpointRequest, snapshot workloadagentcore.SubprocessSnapshot,
	adoption workloads.PausedProcessAdoption) (workloadagentcore.CheckpointRef, workloadagentcore.SubprocessSnapshotRef, error) {
	_, manifestErr := checkpoint.Manifest.JSON()
	if a == nil || a.Pool == nil || a.Checkpoints == nil || a.Snapshots == nil || ctx == nil || ctx.Err() != nil ||
		snapshot.Validate() != nil || manifestErr != nil ||
		checkpoint.Manifest.TenantID != snapshot.TenantID || checkpoint.Manifest.RunID != snapshot.RunID ||
		checkpoint.Manifest.AttemptID != snapshot.AttemptID || checkpoint.Manifest.Generation != generationName(snapshot.Generation) ||
		checkpoint.Manifest.Subprocess.Type != snapshot.Subprocess.Type ||
		checkpoint.Manifest.Subprocess.Version != snapshot.Subprocess.Version ||
		snapshot.State != workloadagentcore.ProcessWaiting || snapshot.Approval == nil ||
		string(adoption.Checkpoint.TenantID) != checkpoint.Manifest.TenantID || string(adoption.Checkpoint.RunID) != checkpoint.Manifest.RunID ||
		adoption.Checkpoint.AttemptID != checkpoint.Manifest.AttemptID || adoption.Checkpoint.Generation != snapshot.Generation ||
		adoption.Checkpoint.SubprocessType != "speckit" || adoption.Checkpoint.SubprocessVersion != "1" ||
		adoption.SnapshotRevision != snapshot.Revision {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	checkpointRef, err := a.Checkpoints.Save(ctx, checkpoint)
	if err != nil || checkpointRef.TenantID != checkpoint.Manifest.TenantID || checkpointRef.RunID != checkpoint.Manifest.RunID ||
		checkpointRef.AttemptID != checkpoint.Manifest.AttemptID || checkpointRef.Generation != checkpoint.Manifest.Generation {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	manifestDigest, err := checkpoint.Manifest.SHA256()
	if err != nil || checkpointRef.ManifestSHA256 != manifestDigest {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	snapshotRef, err := a.Snapshots.Save(ctx, snapshot)
	if err != nil || snapshotRef.TenantID != snapshot.TenantID || snapshotRef.RunID != snapshot.RunID ||
		snapshotRef.AttemptID != snapshot.AttemptID || snapshotRef.Generation != snapshot.Generation || snapshotRef.Revision != snapshot.Revision ||
		snapshotRef.SubprocessType != snapshot.Subprocess.Type {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	snapshotDigest, err := snapshot.SHA256()
	if err != nil || snapshotRef.SHA256 != snapshotDigest {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	checkpointJSON, err := checkpointRef.JSON()
	if err != nil {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	snapshotJSON, err := json.Marshal(snapshotRef)
	if err != nil {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	if adoption.Checkpoint.Now.IsZero() {
		if a.Now == nil {
			adoption.Checkpoint.Now = time.Now().UTC()
		} else {
			adoption.Checkpoint.Now = a.Now().UTC()
		}
	}
	adoption.Checkpoint.Reference = string(checkpointJSON)
	adoption.SnapshotReference = string(snapshotJSON)
	_, err = transaction.Within(ctx, a.Pool, a.Policy, func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, workloads.AdoptPausedProcess(ctx, tx, adoption)
	})
	if err != nil {
		return workloadagentcore.CheckpointRef{}, workloadagentcore.SubprocessSnapshotRef{}, ErrPausedProcessCheckpointAdoption
	}
	return checkpointRef, snapshotRef, nil
}
