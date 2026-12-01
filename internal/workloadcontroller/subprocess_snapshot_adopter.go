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

var ErrSubprocessSnapshotAdoption = errors.New("Workload Subprocess state could not be safely adopted")

// SubprocessSnapshotAdopter persists an immutable progress snapshot first,
// then makes it visible through the revision/attempt/lease-fenced DSQL update.
// A failed transaction leaves an unreferenced immutable object for cleanup.
type SubprocessSnapshotAdopter struct {
	Pool   transaction.Beginner
	Policy transaction.Policy
	Store  workloadagentcore.SubprocessSnapshotStore
	Now    func() time.Time
}

func (a *SubprocessSnapshotAdopter) SaveAndAdopt(ctx context.Context, snapshot workloadagentcore.SubprocessSnapshot,
	adoption workloads.SubprocessSnapshotAdoption) (workloadagentcore.SubprocessSnapshotRef, error) {
	if a == nil || a.Pool == nil || a.Store == nil || ctx == nil || ctx.Err() != nil || snapshot.Validate() != nil ||
		snapshot.TenantID != string(adoption.TenantID) || snapshot.RunID != string(adoption.RunID) ||
		snapshot.AttemptID != adoption.AttemptID || snapshot.Generation != adoption.Generation ||
		snapshot.Revision != adoption.SnapshotRevision || adoption.RunRevision < 1 || adoption.LeaseOwner == "" {
		return workloadagentcore.SubprocessSnapshotRef{}, ErrSubprocessSnapshotAdoption
	}
	ref, err := a.Store.Save(ctx, snapshot)
	if err != nil || ref.TenantID != snapshot.TenantID || ref.RunID != snapshot.RunID || ref.AttemptID != snapshot.AttemptID ||
		ref.SubprocessType != snapshot.Subprocess.Type || ref.Generation != snapshot.Generation || ref.Revision != snapshot.Revision {
		return workloadagentcore.SubprocessSnapshotRef{}, ErrSubprocessSnapshotAdoption
	}
	digest, err := snapshot.SHA256()
	if err != nil || ref.SHA256 != digest {
		return workloadagentcore.SubprocessSnapshotRef{}, ErrSubprocessSnapshotAdoption
	}
	reference, err := json.Marshal(ref)
	if err != nil {
		return workloadagentcore.SubprocessSnapshotRef{}, ErrSubprocessSnapshotAdoption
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
		return struct{}{}, workloads.AdoptSubprocessSnapshot(ctx, tx, adoption)
	}); err != nil {
		return workloadagentcore.SubprocessSnapshotRef{}, ErrSubprocessSnapshotAdoption
	}
	return ref, nil
}
