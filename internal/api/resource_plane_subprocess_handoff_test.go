package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadcontroller"
)

func TestResourcePlaneSubprocessHandoffValidatesMetadataPins(t *testing.T) {
	archive := []byte("checkpoint archive")
	archiveDigest := sha256.Sum256(archive)
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: "tenant_handoff", RunID: "run_handoff",
		AttemptID: "attempt_handoff", Generation: 1, Revision: 2,
		Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1",
		State: workloadagentcore.ProcessWaiting, CurrentStep: "review_spec",
		Approval: &workloadagentcore.SubprocessApproval{ID: "approval_1", Revision: 2, Summary: "Review spec"}, UpdatedAt: time.Now().UTC()}
	manifest := workloadagentcore.CheckpointManifest{SchemaVersion: 2, TenantID: snapshot.TenantID, RunID: snapshot.RunID,
		AttemptID: snapshot.AttemptID, Generation: "generation-001", Subprocess: workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"},
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: hex.EncodeToString(make([]byte, sha256.Size)),
		ArchiveSHA256: hex.EncodeToString(archiveDigest[:]), ArchiveBytes: int64(len(archive))}
	manifestDigest, err := manifest.SHA256()
	if err != nil {
		t.Fatal(err)
	}
	snapshotDigest, err := snapshot.SHA256()
	if err != nil {
		t.Fatal(err)
	}
	handoff := workloadcontroller.SubprocessHandoff{Attempt: workloadagentcore.SubprocessInvocationPins{TenantID: snapshot.TenantID,
		RunID: snapshot.RunID, AttemptID: snapshot.AttemptID, ResourcePlaneID: "rp_handoff", Generation: snapshot.Generation,
		RepositoryID: 42, CommitSHA: manifest.CommitSHA, SourceSHA256: hex.EncodeToString(make([]byte, sha256.Size))},
		Manifest: manifest, Checkpoint: workloadagentcore.CheckpointRef{TenantID: snapshot.TenantID, RunID: snapshot.RunID,
			AttemptID: snapshot.AttemptID, Generation: manifest.Generation, ManifestSHA256: manifestDigest},
		Snapshot: snapshot, SnapshotRef: workloadagentcore.SubprocessSnapshotRef{TenantID: snapshot.TenantID, RunID: snapshot.RunID,
			AttemptID: snapshot.AttemptID, SubprocessType: "speckit", Generation: snapshot.Generation, Revision: snapshot.Revision,
			SHA256: snapshotDigest}}
	if !validResourcePlaneSubprocessHandoff(handoff, domain.ResourcePlaneID("rp_handoff")) {
		t.Fatal("valid metadata-only handoff was rejected")
	}
	checkpointJSON, _ := handoff.Checkpoint.JSON()
	snapshotJSON, _ := json.Marshal(handoff.SnapshotRef)
	run := domain.WorkloadRun{ID: domain.WorkloadRunID(snapshot.RunID), TenantID: domain.TenantID(snapshot.TenantID),
		Kind: domain.WorkloadAgent, State: domain.WorkloadWaitingApproval, SubprocessType: "speckit",
		CheckpointRef: string(checkpointJSON), CheckpointAttemptID: snapshot.AttemptID, CheckpointGeneration: snapshot.Generation,
		SubprocessStateRef: string(snapshotJSON), SubprocessStateRevision: snapshot.Revision,
		SubprocessStateAttemptID: snapshot.AttemptID, SubprocessStateGeneration: snapshot.Generation}
	if !exactSubprocessHandoffReplay(run, handoff) {
		t.Fatal("did not recognize an exact retry after successful adoption")
	}
	run.SubprocessStateRevision++
	if exactSubprocessHandoffReplay(run, handoff) {
		t.Fatal("accepted a replay for a different adopted snapshot revision")
	}
	handoff.Snapshot.CurrentStep = "implement"
	if validResourcePlaneSubprocessHandoff(handoff, domain.ResourcePlaneID("rp_handoff")) {
		t.Fatal("handoff accepted metadata that no longer matches its immutable snapshot reference")
	}
}
