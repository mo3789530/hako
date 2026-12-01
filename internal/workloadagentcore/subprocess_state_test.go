package workloadagentcore

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func validSubprocessSnapshot() SubprocessSnapshot {
	return SubprocessSnapshot{
		SchemaVersion: 1,
		TenantID:      "tenant-1",
		RunID:         "run-1",
		AttemptID:     "attempt-1",
		Generation:    2,
		Revision:      3,
		Subprocess:    SubprocessStateSpec{Type: "speckit", Version: "1"},
		WorkflowRunID: "workflow_1",
		State:         ProcessRunning,
		CurrentStep:   "plan",
		Artifacts: []SubprocessArtifact{{ID: "artifact-1", Name: "plan.md", Kind: "other", SizeBytes: 32,
			SHA256: strings.Repeat("a", 64)}},
		UpdatedAt: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC),
	}
}

func TestDecodeSubprocessSnapshotRefRejectsDuplicateIdentityFields(t *testing.T) {
	ref := SubprocessSnapshotRef{TenantID: "tenant-1", RunID: "run-1", AttemptID: "attempt-1", SubprocessType: "speckit",
		Generation: 1, Revision: 1, SHA256: strings.Repeat("a", 64)}
	encoded, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeSubprocessSnapshotRef(encoded); err != nil {
		t.Fatalf("valid snapshot ref rejected: %v", err)
	}
	duplicate := strings.Replace(string(encoded), `"tenant_id":"tenant-1"`, `"tenant_id":"tenant-1","tenant_id":"tenant-2"`, 1)
	if _, err := DecodeSubprocessSnapshotRef([]byte(duplicate)); !errors.Is(err, ErrSubprocessSnapshot) {
		t.Fatalf("duplicate snapshot ref identity accepted: %v", err)
	}
}

func TestSubprocessSnapshotRoundTripIsAttemptBoundAndPublicSafe(t *testing.T) {
	snapshot := validSubprocessSnapshot()
	snapshot.Artifacts[0].Name = "specs/feature/spec.md"
	encoded, err := EncodeSubprocessSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSubprocessSnapshot(encoded)
	if err != nil || decoded.TenantID != snapshot.TenantID || decoded.RunID != snapshot.RunID ||
		decoded.AttemptID != snapshot.AttemptID || decoded.Generation != snapshot.Generation || decoded.Revision != snapshot.Revision {
		t.Fatalf("snapshot round trip = %+v, %v", decoded, err)
	}
	if strings.Contains(string(encoded), "storage_ref") || strings.Contains(string(encoded), "checkpoint_ref") || strings.Contains(string(encoded), "s3://") {
		t.Fatalf("snapshot exposed a private storage reference: %s", encoded)
	}
	first, err := snapshot.SHA256()
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Revision++
	second, err := snapshot.SHA256()
	if err != nil || first == second {
		t.Fatalf("revision change did not change snapshot digest: %q %q %v", first, second, err)
	}
}

func TestSubprocessSnapshotRequiresRevisionBoundSpecKitApproval(t *testing.T) {
	snapshot := validSubprocessSnapshot()
	snapshot.State = ProcessWaiting
	snapshot.Approval = &SubprocessApproval{ID: "approval-1", Revision: snapshot.Revision, Summary: "Review the plan"}
	if err := snapshot.Validate(); err != nil {
		t.Fatalf("valid approval snapshot rejected: %v", err)
	}
	snapshot.Approval.Revision--
	if !errors.Is(snapshot.Validate(), ErrSubprocessSnapshot) {
		t.Fatal("accepted approval bound to a stale snapshot revision")
	}
	snapshot = validSubprocessSnapshot()
	snapshot.Subprocess.Type = "direct"
	snapshot.State = ProcessWaiting
	snapshot.Approval = &SubprocessApproval{ID: "approval-1", Revision: snapshot.Revision, Summary: "Review"}
	if !errors.Is(snapshot.Validate(), ErrSubprocessSnapshot) {
		t.Fatal("accepted approval state for Direct subprocess")
	}
	snapshot = validSubprocessSnapshot()
	snapshot.State = ProcessCancelled
	if err := snapshot.Validate(); err != nil {
		t.Fatalf("valid cancelled snapshot rejected: %v", err)
	}
}

func TestSubprocessSnapshotRejectsInvalidAndPrivateFields(t *testing.T) {
	for name, mutate := range map[string]func(*SubprocessSnapshot){
		"unknown state":           func(s *SubprocessSnapshot) { s.State = "paused" },
		"missing workflow run id": func(s *SubprocessSnapshot) { s.WorkflowRunID = "" },
		"invalid workflow run id": func(s *SubprocessSnapshot) { s.WorkflowRunID = "../workflow" },
		"invalid identity":        func(s *SubprocessSnapshot) { s.RunID = "../run" },
		"invalid step":            func(s *SubprocessSnapshot) { s.CurrentStep = "Plan\nsecret" },
		"failed without code":     func(s *SubprocessSnapshot) { s.State = ProcessFailed },
		"raw error":               func(s *SubprocessSnapshot) { s.State, s.ErrorCode = ProcessFailed, "model key=secret" },
		"unknown error code":      func(s *SubprocessSnapshot) { s.State, s.ErrorCode = ProcessFailed, "secret_exposed" },
		"unknown artifact kind":   func(s *SubprocessSnapshot) { s.Artifacts[0].Kind = "private_s3" },
		"path-like artifact name": func(s *SubprocessSnapshot) { s.Artifacts[0].Name = "../../plan.md" },
		"absolute artifact name":  func(s *SubprocessSnapshot) { s.Artifacts[0].Name = "/etc/passwd" },
		"bad artifact digest":     func(s *SubprocessSnapshot) { s.Artifacts[0].SHA256 = "not-a-digest" },
		"duplicate artifact":      func(s *SubprocessSnapshot) { s.Artifacts = append(s.Artifacts, s.Artifacts[0]) },
		"non-UTC timestamp":       func(s *SubprocessSnapshot) { s.UpdatedAt = s.UpdatedAt.In(time.FixedZone("offset", 3600)) },
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := validSubprocessSnapshot()
			mutate(&snapshot)
			if !errors.Is(snapshot.Validate(), ErrSubprocessSnapshot) {
				t.Fatal("accepted invalid snapshot")
			}
		})
	}

	encoded, err := EncodeSubprocessSnapshot(validSubprocessSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range [][]byte{
		[]byte(strings.TrimSuffix(string(encoded), "}") + `,"storage_ref":"s3://secret/object"}`),
		[]byte(strings.Replace(string(encoded), `"state":"running"`, `"state":"running","state":"completed"`, 1)),
		[]byte(strings.TrimSpace(string(encoded)) + ` {}`),
		[]byte(strings.Repeat("x", maxSubprocessSnapshotBytes+1)),
	} {
		if _, err := DecodeSubprocessSnapshot(private); !errors.Is(err, ErrSubprocessSnapshot) {
			t.Fatalf("accepted unknown, duplicate, trailing, or oversized snapshot: %v", err)
		}
	}
}
