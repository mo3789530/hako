package workloadcontroller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

var ErrCheckpointAdoption = errors.New("Workload checkpoint could not be safely adopted")

// CheckpointAdopter writes the immutable checkpoint before entering the DSQL
// transaction that fences and adopts its reference. If adoption conflicts,
// the object is intentionally left for the unreferenced-object cleanup pass.
type CheckpointAdopter struct {
	Pool   transaction.Beginner
	Policy transaction.Policy
	Store  workloadagentcore.CheckpointStore
	Now    func() time.Time
}

func (a *CheckpointAdopter) SaveAndAdopt(ctx context.Context, request workloadagentcore.SaveCheckpointRequest,
	adoption workloads.CheckpointAdoption) (workloadagentcore.CheckpointRef, error) {
	if a == nil || a.Pool == nil || a.Store == nil || ctx == nil || ctx.Err() != nil ||
		request.Manifest.TenantID != string(adoption.TenantID) || request.Manifest.RunID != string(adoption.RunID) ||
		request.Manifest.AttemptID != adoption.AttemptID || request.Manifest.Generation != generationName(adoption.Generation) ||
		request.Manifest.Subprocess.Type != adoption.SubprocessType || request.Manifest.Subprocess.Version != adoption.SubprocessVersion {
		return workloadagentcore.CheckpointRef{}, ErrCheckpointAdoption
	}
	if _, err := request.Manifest.JSON(); err != nil {
		return workloadagentcore.CheckpointRef{}, ErrCheckpointAdoption
	}
	ref, err := a.Store.Save(ctx, request)
	if err != nil || ref.TenantID != request.Manifest.TenantID || ref.RunID != request.Manifest.RunID ||
		ref.AttemptID != request.Manifest.AttemptID || ref.Generation != request.Manifest.Generation {
		return workloadagentcore.CheckpointRef{}, ErrCheckpointAdoption
	}
	digest, err := request.Manifest.SHA256()
	if err != nil || ref.ManifestSHA256 != digest {
		return workloadagentcore.CheckpointRef{}, ErrCheckpointAdoption
	}
	reference, err := ref.JSON()
	if err != nil {
		return workloadagentcore.CheckpointRef{}, ErrCheckpointAdoption
	}
	if adoption.Now.IsZero() {
		if a.Now == nil {
			adoption.Now = time.Now().UTC()
		} else {
			adoption.Now = a.Now().UTC()
		}
	}
	adoption.Reference = string(reference)
	if _, err := transaction.Within(ctx, a.Pool, a.Policy, func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, workloads.AdoptCheckpoint(ctx, tx, adoption)
	}); err != nil {
		return workloadagentcore.CheckpointRef{}, ErrCheckpointAdoption
	}
	return ref, nil
}

func generationName(generation int64) string {
	return fmt.Sprintf("generation-%03d", generation)
}
