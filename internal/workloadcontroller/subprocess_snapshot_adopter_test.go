package workloadcontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

type subprocessSnapshotAdopterStore struct {
	calls int
	ref   workloadagentcore.SubprocessSnapshotRef
}

func (s *subprocessSnapshotAdopterStore) Save(_ context.Context, snapshot workloadagentcore.SubprocessSnapshot) (workloadagentcore.SubprocessSnapshotRef, error) {
	s.calls++
	if s.ref.SHA256 == "" {
		digest, _ := snapshot.SHA256()
		s.ref = workloadagentcore.SubprocessSnapshotRef{TenantID: snapshot.TenantID, RunID: snapshot.RunID,
			AttemptID: snapshot.AttemptID, SubprocessType: snapshot.Subprocess.Type, Generation: snapshot.Generation,
			Revision: snapshot.Revision, SHA256: digest}
	}
	return s.ref, nil
}

func (*subprocessSnapshotAdopterStore) Load(context.Context, workloadagentcore.SubprocessSnapshotRef) (workloadagentcore.SubprocessSnapshot, error) {
	return workloadagentcore.SubprocessSnapshot{}, errors.New("not implemented")
}

func (*subprocessSnapshotAdopterStore) Delete(context.Context, workloadagentcore.SubprocessSnapshotRef) error {
	return errors.New("not implemented")
}

func TestSubprocessSnapshotAdopterValidatesIdentityBeforeWriting(t *testing.T) {
	store := &subprocessSnapshotAdopterStore{}
	adopter := &SubprocessSnapshotAdopter{Pool: checkpointAdopterBeginFailure{}, Store: store}
	adoption := subprocessSnapshotAdoptionFixture()
	adoption.AttemptID = "other_attempt"
	if _, err := adopter.SaveAndAdopt(context.Background(), subprocessSnapshotFixture(), adoption); !errors.Is(err, ErrSubprocessSnapshotAdoption) {
		t.Fatalf("identity mismatch error = %v", err)
	}
	if store.calls != 0 {
		t.Fatalf("wrote snapshot before validating identity: calls=%d", store.calls)
	}
}

func TestSubprocessSnapshotAdopterWritesBeforeDatabaseTransaction(t *testing.T) {
	store := &subprocessSnapshotAdopterStore{}
	adopter := &SubprocessSnapshotAdopter{Pool: checkpointAdopterBeginFailure{}, Store: store,
		Now: func() time.Time { return time.Unix(10, 0).UTC() }}
	if _, err := adopter.SaveAndAdopt(context.Background(), subprocessSnapshotFixture(), subprocessSnapshotAdoptionFixture()); !errors.Is(err, ErrSubprocessSnapshotAdoption) {
		t.Fatalf("database failure error = %v", err)
	}
	if store.calls != 1 {
		t.Fatalf("snapshot save did not precede database transaction: calls=%d", store.calls)
	}
}

func TestSubprocessSnapshotAdopterRejectsStoreDigestMismatch(t *testing.T) {
	store := &subprocessSnapshotAdopterStore{ref: workloadagentcore.SubprocessSnapshotRef{
		TenantID: "tenant_1", RunID: "run_1", AttemptID: "attempt_1", SubprocessType: "speckit", Generation: 1, Revision: 1,
		SHA256: hex.EncodeToString(make([]byte, sha256.Size)),
	}}
	adopter := &SubprocessSnapshotAdopter{Pool: checkpointAdopterBeginFailure{}, Store: store}
	if _, err := adopter.SaveAndAdopt(context.Background(), subprocessSnapshotFixture(), subprocessSnapshotAdoptionFixture()); !errors.Is(err, ErrSubprocessSnapshotAdoption) {
		t.Fatalf("digest mismatch error = %v", err)
	}
	if store.calls != 1 {
		t.Fatalf("snapshot store calls = %d, want 1", store.calls)
	}
}

func subprocessSnapshotFixture() workloadagentcore.SubprocessSnapshot {
	return workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: "tenant_1", RunID: "run_1", AttemptID: "attempt_1",
		Generation: 1, Revision: 1, Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1",
		State: workloadagentcore.ProcessRunning, UpdatedAt: time.Unix(10, 0).UTC()}
}

func subprocessSnapshotAdoptionFixture() workloads.SubprocessSnapshotAdoption {
	return workloads.SubprocessSnapshotAdoption{TenantID: domain.TenantID("tenant_1"), RunID: domain.WorkloadRunID("run_1"),
		RunRevision: 2, SnapshotRevision: 1, AttemptID: "attempt_1", Generation: 1, LeaseOwner: "lease-owner",
		Now: time.Unix(10, 0).UTC()}
}
