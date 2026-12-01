package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

func TestWorkloadSubprocessStatusProjectsOnlyPublicSnapshotFields(t *testing.T) {
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: "tenant_public", RunID: "run_public", AttemptID: "attempt_1",
		Generation: 1, Revision: 7, Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1",
		State: workloadagentcore.ProcessWaiting, CurrentStep: "review_spec", UpdatedAt: now,
		Approval: &workloadagentcore.SubprocessApproval{ID: "approval_1", Revision: 7, Summary: "Review the specification"}}
	status := subprocessStatusFromSnapshot(snapshot)
	if !status.Available || status.State != "waiting_approval" || status.Revision != 7 || status.Approval == nil || status.UpdatedAt == nil || !status.UpdatedAt.Equal(now) {
		t.Fatalf("public subprocess projection = %#v", status)
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"attempt_1", "workflow_1", "checkpoint", "sha256", "s3://", "object_key", "storage_ref"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public status leaked %q: %s", forbidden, encoded)
		}
	}
}

func TestValidateSubprocessSnapshotForRunFencesIdentityAndRevision(t *testing.T) {
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: "tenant_public", RunID: "run_public", AttemptID: "attempt_1",
		Generation: 2, Revision: 7, Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1",
		State: workloadagentcore.ProcessRunning, CurrentStep: "implement", UpdatedAt: time.Now().UTC()}
	digest, err := snapshot.SHA256()
	if err != nil {
		t.Fatal(err)
	}
	ref := workloadagentcore.SubprocessSnapshotRef{TenantID: snapshot.TenantID, RunID: snapshot.RunID, AttemptID: snapshot.AttemptID,
		SubprocessType: snapshot.Subprocess.Type, Generation: snapshot.Generation, Revision: snapshot.Revision, SHA256: digest}
	run := domain.WorkloadRun{TenantID: domain.TenantID(snapshot.TenantID), ID: domain.WorkloadRunID(snapshot.RunID), SubprocessType: "speckit", SubprocessVersion: "1"}
	if err := validateSubprocessSnapshotForRun(snapshot, ref, run); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	ref.Revision++
	if err := validateSubprocessSnapshotForRun(snapshot, ref, run); err == nil {
		t.Fatal("snapshot with a different referenced revision was accepted")
	}
	ref.Revision--
	run.SubprocessType = "direct"
	if err := validateSubprocessSnapshotForRun(snapshot, ref, run); err == nil {
		t.Fatal("snapshot for a different run subprocess was accepted")
	}
}
