package workloadcontroller

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

var ErrDSQLSubprocessResumeBroker = errors.New("approved Subprocess checkpoint could not be resolved")

// DSQLSubprocessResumeBroker combines DSQL's approval/run references with
// immutable checkpoint and snapshot objects. DSQL remains the authority for
// whether the approval was accepted; it does not store workflow state or bytes.
type DSQLSubprocessResumeBroker struct {
	Pool        transaction.Beginner
	Policy      transaction.Policy
	Checkpoints workloadagentcore.CheckpointStore
	Snapshots   workloadagentcore.SubprocessSnapshotStore
}

type approvedSubprocessRefs struct {
	run              domain.WorkloadRun
	checkpoint       workloadagentcore.CheckpointRef
	snapshot         workloadagentcore.SubprocessSnapshotRef
	decision         string
	decisionRevision int64
}

func (b *DSQLSubprocessResumeBroker) ResolveApprovedSubprocessResume(ctx context.Context,
	base workloadagentcore.SubprocessInvocationRequest) (SubprocessResumeMaterial, error) {
	if b == nil || b.Pool == nil || b.Checkpoints == nil || b.Snapshots == nil || ctx == nil || ctx.Err() != nil ||
		base.Mode != workloadagentcore.SubprocessInvocationStart || base.Subprocess.Type != "speckit" || base.Subprocess.Version != "1" ||
		base.Command.TenantID == "" || base.Command.WorkloadRunID == "" || base.Command.AttemptID == "" || base.Command.Generation < 2 {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	refs, err := transaction.Within(ctx, b.Pool, b.Policy, func(ctx context.Context, tx pgx.Tx) (approvedSubprocessRefs, error) {
		run, err := workloads.Get(ctx, tx, domain.TenantID(base.Command.TenantID), domain.WorkloadRunID(base.Command.WorkloadRunID))
		if err != nil || run.Kind != domain.WorkloadAgent || run.SubprocessType != "speckit" || run.SubprocessVersion != "1" ||
			run.ResourcePlaneID != domain.ResourcePlaneID(base.Command.ResourcePlaneID) || run.DesiredState != domain.WorkloadDesiredRunning ||
			run.State != domain.WorkloadRunning || run.CommitSHA != base.CommitSHA ||
			run.CheckpointRef == "" || run.SubprocessStateRef == "" || run.CheckpointAttemptID != run.SubprocessStateAttemptID ||
			run.CheckpointGeneration != run.SubprocessStateGeneration || run.CheckpointGeneration >= base.Command.Generation {
			return approvedSubprocessRefs{}, ErrDSQLSubprocessResumeBroker
		}
		checkpoint, err := workloadagentcore.DecodeCheckpointRef([]byte(run.CheckpointRef))
		if err != nil || checkpoint.TenantID != string(run.TenantID) || checkpoint.RunID != string(run.ID) ||
			checkpoint.AttemptID != run.CheckpointAttemptID || checkpoint.Generation != generationName(run.CheckpointGeneration) {
			return approvedSubprocessRefs{}, ErrDSQLSubprocessResumeBroker
		}
		snapshot, err := workloadagentcore.DecodeSubprocessSnapshotRef([]byte(run.SubprocessStateRef))
		if err != nil || snapshot.TenantID != string(run.TenantID) || snapshot.RunID != string(run.ID) ||
			snapshot.AttemptID != run.SubprocessStateAttemptID || snapshot.Generation != run.SubprocessStateGeneration ||
			snapshot.Revision != run.SubprocessStateRevision || snapshot.SubprocessType != "speckit" {
			return approvedSubprocessRefs{}, ErrDSQLSubprocessResumeBroker
		}
		return approvedSubprocessRefs{run: run, checkpoint: checkpoint, snapshot: snapshot}, nil
	})
	if err != nil {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	snapshot, err := b.Snapshots.Load(ctx, refs.snapshot)
	if err != nil || validateResumeBrokerSnapshot(snapshot, refs.snapshot, refs.run) != nil ||
		snapshot.State != workloadagentcore.ProcessWaiting || snapshot.Approval == nil || snapshot.Approval.Revision != snapshot.Revision {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	decision, err := transaction.Within(ctx, b.Pool, b.Policy, func(ctx context.Context, tx pgx.Tx) (approvedSubprocessRefs, error) {
		current, err := workloads.Get(ctx, tx, refs.run.TenantID, refs.run.ID)
		if err != nil || current.Revision != refs.run.Revision || current.State != domain.WorkloadRunning ||
			current.CheckpointRef != refs.run.CheckpointRef || current.SubprocessStateRef != refs.run.SubprocessStateRef ||
			current.SubprocessStateRevision != snapshot.Revision || current.CheckpointAttemptID != snapshot.AttemptID ||
			current.CheckpointGeneration != snapshot.Generation {
			return approvedSubprocessRefs{}, ErrDSQLSubprocessResumeBroker
		}
		var active bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM workload_run_attempts a
			WHERE a.tenant_id=$1 AND a.workload_run_id=$2 AND a.id=$3 AND a.generation=$4
			AND a.resource_plane_id=$5 AND a.idempotency_token=$6 AND a.state IN ('accepted','running')
			AND NOT EXISTS (SELECT 1 FROM workload_run_attempts newer
				WHERE newer.tenant_id=a.tenant_id AND newer.workload_run_id=a.workload_run_id AND newer.generation>a.generation)
		)`, current.TenantID, current.ID, base.Command.AttemptID, base.Command.Generation,
			base.Command.ResourcePlaneID, base.Command.IdempotencyToken).Scan(&active)
		if err != nil || !active {
			return approvedSubprocessRefs{}, ErrDSQLSubprocessResumeBroker
		}
		var result approvedSubprocessRefs
		err = tx.QueryRow(ctx, `SELECT decision,snapshot_revision FROM workload_subprocess_approval_decisions
			WHERE tenant_id=$1 AND workload_run_id=$2 AND approval_id=$3`, refs.run.TenantID, refs.run.ID, snapshot.Approval.ID).
			Scan(&result.decision, &result.decisionRevision)
		if err != nil || result.decisionRevision != snapshot.Revision || (result.decision != "approve" && result.decision != "reject") {
			return approvedSubprocessRefs{}, ErrDSQLSubprocessResumeBroker
		}
		return result, nil
	})
	if err != nil {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	manifestReader, ok := b.Checkpoints.(workloadagentcore.CheckpointManifestReader)
	if !ok {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	manifest, err := manifestReader.ReadManifest(ctx, refs.checkpoint)
	if err != nil || manifest.TenantID != snapshot.TenantID || manifest.RunID != snapshot.RunID ||
		manifest.AttemptID != snapshot.AttemptID || manifest.Generation != generationName(snapshot.Generation) ||
		manifest.Subprocess.Type != snapshot.Subprocess.Type || manifest.Subprocess.Version != snapshot.Subprocess.Version ||
		manifest.CommitSHA != base.CommitSHA || manifest.SourceSHA256 != base.SourceSHA256 {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	tempDir, err := os.MkdirTemp("", "hako-subprocess-resume-broker-")
	if err != nil {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	defer os.RemoveAll(tempDir)
	archivePath := filepath.Join(tempDir, "checkpoint.tar.zst")
	if err := b.Checkpoints.Restore(ctx, refs.checkpoint, archivePath); err != nil {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil || int64(len(archive)) != manifest.ArchiveBytes {
		return SubprocessResumeMaterial{}, ErrDSQLSubprocessResumeBroker
	}
	return SubprocessResumeMaterial{Snapshot: snapshot, SnapshotRef: refs.snapshot, Manifest: manifest,
		Checkpoint: refs.checkpoint, Archive: archive, Decision: decision.decision}, nil
}

func validateResumeBrokerSnapshot(snapshot workloadagentcore.SubprocessSnapshot, ref workloadagentcore.SubprocessSnapshotRef,
	run domain.WorkloadRun) error {
	if snapshot.Validate() != nil || ref.Validate() != nil || snapshot.TenantID != string(run.TenantID) || snapshot.RunID != string(run.ID) ||
		snapshot.TenantID != ref.TenantID || snapshot.RunID != ref.RunID || snapshot.AttemptID != ref.AttemptID ||
		snapshot.Generation != ref.Generation || snapshot.Revision != ref.Revision || snapshot.Subprocess.Type != "speckit" ||
		snapshot.Subprocess.Type != ref.SubprocessType || snapshot.Subprocess.Type != run.SubprocessType ||
		snapshot.Subprocess.Version != run.SubprocessVersion {
		return ErrDSQLSubprocessResumeBroker
	}
	digest, err := snapshot.SHA256()
	if err != nil || digest != ref.SHA256 {
		return ErrDSQLSubprocessResumeBroker
	}
	return nil
}

var _ SubprocessResumeBroker = (*DSQLSubprocessResumeBroker)(nil)
