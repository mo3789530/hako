package workloadcontroller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

func TestPausedProcessAdopterValidatesBothIdentitiesBeforeWriting(t *testing.T) {
	checkpoints := &checkpointAdopterStore{}
	snapshots := &subprocessSnapshotAdopterStore{}
	adopter := &PausedProcessCheckpointAdopter{Pool: checkpointAdopterBeginFailure{}, Checkpoints: checkpoints, Snapshots: snapshots}
	checkpoint := pausedCheckpointRequest()
	snapshot := pausedSnapshot()
	input := pausedAdoptionFixture()
	input.Checkpoint.AttemptID = "different_attempt"
	if _, _, err := adopter.SaveAndAdopt(context.Background(), checkpoint, snapshot, input); !errors.Is(err, ErrPausedProcessCheckpointAdoption) {
		t.Fatalf("identity mismatch error = %v", err)
	}
	if checkpoints.calls != 0 || snapshots.calls != 0 {
		t.Fatalf("stored objects before identity validation: checkpoint=%d snapshot=%d", checkpoints.calls, snapshots.calls)
	}
}

func TestPausedProcessAdopterSavesBothObjectsBeforeFencedTransaction(t *testing.T) {
	checkpoints := &checkpointAdopterStore{}
	snapshots := &subprocessSnapshotAdopterStore{}
	adopter := &PausedProcessCheckpointAdopter{Pool: checkpointAdopterBeginFailure{}, Checkpoints: checkpoints, Snapshots: snapshots,
		Now: func() time.Time { return time.Unix(10, 0).UTC() }}
	_, _, err := adopter.SaveAndAdopt(context.Background(), pausedCheckpointRequest(), pausedSnapshot(), pausedAdoptionFixture())
	if !errors.Is(err, ErrPausedProcessCheckpointAdoption) {
		t.Fatalf("database failure error = %v", err)
	}
	if checkpoints.calls != 1 || snapshots.calls != 1 {
		t.Fatalf("immutable objects were not both persisted before transaction: checkpoint=%d snapshot=%d", checkpoints.calls, snapshots.calls)
	}
}

func TestPausedProcessAdopterRejectsNonWaitingSnapshot(t *testing.T) {
	checkpoints := &checkpointAdopterStore{}
	snapshots := &subprocessSnapshotAdopterStore{}
	adopter := &PausedProcessCheckpointAdopter{Pool: checkpointAdopterBeginFailure{}, Checkpoints: checkpoints, Snapshots: snapshots}
	snapshot := pausedSnapshot()
	snapshot.State = workloadagentcore.ProcessRunning
	snapshot.Approval = nil
	if _, _, err := adopter.SaveAndAdopt(context.Background(), pausedCheckpointRequest(), snapshot, pausedAdoptionFixture()); !errors.Is(err, ErrPausedProcessCheckpointAdoption) {
		t.Fatalf("running snapshot error = %v", err)
	}
	if checkpoints.calls != 0 || snapshots.calls != 0 {
		t.Fatalf("stored non-paused process: checkpoint=%d snapshot=%d", checkpoints.calls, snapshots.calls)
	}
}

func pausedCheckpointRequest() workloadagentcore.SaveCheckpointRequest {
	request := testCheckpointSaveRequest()
	request.Manifest.Subprocess = workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"}
	return request
}

func pausedSnapshot() workloadagentcore.SubprocessSnapshot {
	snapshot := subprocessSnapshotFixture()
	snapshot.State = workloadagentcore.ProcessWaiting
	snapshot.Approval = &workloadagentcore.SubprocessApproval{ID: "approval_1", Revision: 1, Summary: "Review generated specification"}
	return snapshot
}

func pausedAdoptionFixture() workloads.PausedProcessAdoption {
	return workloads.PausedProcessAdoption{Checkpoint: workloads.CheckpointAdoption{TenantID: domain.TenantID("tenant_1"),
		RunID: domain.WorkloadRunID("run_1"), Revision: 2, AttemptID: "attempt_1", Generation: 1, LeaseOwner: "owner",
		SubprocessType: "speckit", SubprocessVersion: "1", Now: time.Unix(10, 0).UTC()}, SnapshotRevision: 1}
}
