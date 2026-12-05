package workloadcontroller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

func TestPersistPausedSubprocessResultReturnsReferenceOnlyHandoff(t *testing.T) {
	ctx := context.Background()
	request, result := pausedSubprocessResultFixture()
	checkpoints := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()

	handoff, err := PersistPausedSubprocessResult(ctx, checkpoints, snapshots, request, result)
	if err != nil {
		t.Fatal(err)
	}
	if handoff.Checkpoint.ManifestSHA256 == "" || handoff.SnapshotRef.SHA256 == "" || handoff.Snapshot.State != workloadagentcore.ProcessWaiting {
		t.Fatalf("handoff omitted persisted metadata: %+v", handoff)
	}
	if got := len(handoff.Snapshot.Artifacts); got != 0 {
		t.Fatalf("snapshot artifacts = %d", got)
	}
	// The serialized handoff is bounded workflow metadata and must not contain
	// the checkpoint archive bytes.
	encoded, err := json.Marshal(handoff)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, result.Archive) {
		t.Fatal("metadata handoff contains checkpoint archive bytes")
	}
	verifiedArchive := t.TempDir() + "/restored.tar.zst"
	if err := checkpoints.Restore(ctx, handoff.Checkpoint, verifiedArchive); err != nil {
		t.Fatalf("checkpoint ref cannot be restored: %v", err)
	}
	reference := SubprocessHandoffReference{Attempt: handoff.Attempt, Checkpoint: handoff.Checkpoint, SnapshotRef: handoff.SnapshotRef}
	encodedReference, err := reference.JSON()
	if err != nil || len(encodedReference) > 8192 {
		t.Fatalf("encode bounded journal reference: bytes=%d err=%v", len(encodedReference), err)
	}
	decodedReference, err := DecodeSubprocessHandoffReference(encodedReference)
	if err != nil || decodedReference != reference {
		t.Fatalf("decode handoff reference = %+v, %v", decodedReference, err)
	}
	reloaded, err := LoadSubprocessHandoff(ctx, decodedReference, checkpoints, snapshots)
	if err != nil || reloaded.SnapshotRef != handoff.SnapshotRef || reloaded.Snapshot.WorkflowRunID != handoff.Snapshot.WorkflowRunID {
		t.Fatalf("reload durable handoff = %+v, %v", reloaded, err)
	}
}

func TestPersistPausedSubprocessResultRejectsForeignAttemptBeforeStorage(t *testing.T) {
	request, result := pausedSubprocessResultFixture()
	result.Attempt.AttemptID = "other_attempt"
	checkpoints := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	if _, err := PersistPausedSubprocessResult(context.Background(), checkpoints, snapshots, request, result); err == nil {
		t.Fatal("foreign attempt result was accepted")
	}
}

func TestAdoptHandoffReloadsImmutableObjectsBeforeFencedTransaction(t *testing.T) {
	request, result := pausedSubprocessResultFixture()
	checkpoints := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	handoff, err := PersistPausedSubprocessResult(context.Background(), checkpoints, snapshots, request, result)
	if err != nil {
		t.Fatal(err)
	}
	pool := &countingHandoffBeginFailure{}
	adopter := &PausedProcessCheckpointAdopter{Pool: pool, Checkpoints: checkpoints, Snapshots: snapshots}
	if err := adopter.AdoptHandoff(context.Background(), handoff, pausedAdoptionFixture()); !errors.Is(err, ErrSubprocessHandoff) {
		t.Fatalf("expected test transaction failure after validation, got %v", err)
	}
	if pool.calls != 1 {
		t.Fatalf("valid metadata handoff did not reach fenced transaction: begin calls=%d", pool.calls)
	}

	pool.calls = 0
	handoff.Snapshot.CurrentStep = "review-plan" // differs from the content addressed snapshot object
	if err := adopter.AdoptHandoff(context.Background(), handoff, pausedAdoptionFixture()); !errors.Is(err, ErrSubprocessHandoff) {
		t.Fatalf("accepted snapshot that differs from immutable storage: %v", err)
	}
	if pool.calls != 0 {
		t.Fatalf("unverified snapshot reached DSQL transaction: begin calls=%d", pool.calls)
	}
}

type countingHandoffBeginFailure struct{ calls int }

func (p *countingHandoffBeginFailure) Begin(context.Context) (pgx.Tx, error) {
	p.calls++
	return nil, errors.New("database unavailable")
}

func pausedSubprocessResultFixture() (workloadagentcore.SubprocessInvocationRequest, workloadagentcore.SubprocessInvocationResult) {
	archive := []byte("checkpoint archive bytes")
	digest := sha256.Sum256(archive)
	source := []byte("source archive bytes")
	sourceDigest := sha256.Sum256(source)
	request := workloadagentcore.SubprocessInvocationRequest{Subprocess: workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"},
		Command: workloadjournal.Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_1", Generation: 1,
			ResourcePlaneID: "rp_1", IdempotencyToken: "token_1"}, RepositoryID: 42,
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: hex.EncodeToString(sourceDigest[:]),
		Task: "implement issue", SourceArchive: source, Mode: workloadagentcore.SubprocessInvocationStart}
	manifest := workloadagentcore.CheckpointManifest{SchemaVersion: 2, TenantID: request.Command.TenantID, RunID: request.Command.WorkloadRunID,
		AttemptID: request.Command.AttemptID, Generation: "generation-001", Subprocess: request.Subprocess, CommitSHA: request.CommitSHA,
		SourceSHA256:  request.SourceSHA256,
		ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive))}
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: request.Command.TenantID, RunID: request.Command.WorkloadRunID,
		AttemptID: request.Command.AttemptID, Generation: 1, Revision: 1, Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1",
		State: workloadagentcore.ProcessWaiting, CurrentStep: "review_spec", Approval: &workloadagentcore.SubprocessApproval{ID: "approval_1", Revision: 1,
			Summary: "Review specification"}, UpdatedAt: time.Unix(10, 0).UTC()}
	result := workloadagentcore.SubprocessInvocationResult{Attempt: workloadagentcore.SubprocessInvocationPinsFromRequest(request), WorkflowRunID: "workflow_1",
		Snapshot: snapshot, Manifest: &manifest, Archive: archive}
	return request, result
}
