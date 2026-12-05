package workloadagentcore

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/workloadjournal"
)

func TestEncodeSubprocessInvocationStartAndResume(t *testing.T) {
	start := subprocessInvocationRequestFixture()
	start.Mode = SubprocessInvocationStart
	start.SourceArchive = []byte("trusted source archive")
	start.SourceSHA256 = digestHex(start.SourceArchive)
	encoded, err := EncodeSubprocessInvocationRequest(start)
	if err != nil {
		t.Fatal(err)
	}
	var startEnvelope map[string]any
	if err := json.Unmarshal(encoded, &startEnvelope); err != nil {
		t.Fatal(err)
	}
	if startEnvelope["schema_version"] != float64(SubprocessProtocolVersion) || startEnvelope["mode"] != "start" || startEnvelope["resume"] != nil {
		t.Fatalf("start envelope = %s", encoded)
	}
	archive, err := base64.StdEncoding.DecodeString(startEnvelope["source_archive_base64"].(string))
	if err != nil || string(archive) != string(start.SourceArchive) {
		t.Fatalf("source archive = %q, err=%v", archive, err)
	}

	resume := subprocessInvocationRequestFixture()
	resume.Command.Generation = 2
	resume.Mode = SubprocessInvocationResume
	resume.Resume = &SubprocessResumeInput{WorkflowRunID: "workflow_1", GateStepID: "review-spec", ApprovalID: "approval_1",
		ApprovalRevision: 4, Decision: "approve", Archive: []byte("previous checkpoint")}
	resume.Resume.Manifest = checkpointManifestFor(resume, "attempt_1", 1, resume.Resume.Archive)
	encoded, err = EncodeSubprocessInvocationRequest(resume)
	if err != nil {
		t.Fatal(err)
	}
	var resumeEnvelope subprocessRequestEnvelope
	if err := json.Unmarshal(encoded, &resumeEnvelope); err != nil {
		t.Fatal(err)
	}
	if resumeEnvelope.Mode != SubprocessInvocationResume || resumeEnvelope.SourceArchive != "" || resumeEnvelope.Resume == nil ||
		resumeEnvelope.Resume.WorkflowRunID != "workflow_1" || resumeEnvelope.Resume.Decision != "approve" ||
		resumeEnvelope.Resume.ArchiveSHA256 != digestHex(resume.Resume.Archive) {
		t.Fatalf("resume envelope = %+v", resumeEnvelope)
	}
}

func TestSubprocessProtocolStartFixtureSharedWithPython(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate subprocess protocol test")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
	fixture, err := os.ReadFile(filepath.Join(root, "coding-agent/tests/data/subprocess-protocol-v2-start.json"))
	if err != nil {
		t.Fatal(err)
	}
	archive := []byte("source archive")
	request := SubprocessInvocationRequest{Subprocess: SubprocessSpec{Type: "speckit", Version: "1"},
		Command: workloadjournal.Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_1",
			Generation: 1, ResourcePlaneID: "rp_1", IdempotencyToken: "token_1"},
		RepositoryID: 42, CommitSHA: "0123456789abcdef0123456789abcdef01234567",
		SourceSHA256: digestHex(archive), Task: "Implement the issue", SourceArchive: archive, Mode: SubprocessInvocationStart}
	encoded, err := EncodeSubprocessInvocationRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if json.Unmarshal(encoded, &got) != nil || json.Unmarshal(fixture, &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Go start envelope differs from the shared Python fixture:\nGo: %s\nfixture: %s", encoded, fixture)
	}
}

func TestEncodeSubprocessInvocationRejectsUntrustedResumePins(t *testing.T) {
	base := subprocessInvocationRequestFixture()
	base.Command.Generation = 2
	base.Mode = SubprocessInvocationResume
	archive := []byte("previous checkpoint")
	base.Resume = &SubprocessResumeInput{WorkflowRunID: "workflow_1", GateStepID: "review-spec", ApprovalID: "approval_1",
		ApprovalRevision: 4, Decision: "approve", Archive: archive}
	base.Resume.Manifest = checkpointManifestFor(base, "attempt_1", 1, archive)
	mutations := map[string]func(*SubprocessInvocationRequest){
		"workflow": func(v *SubprocessInvocationRequest) { v.Resume.WorkflowRunID = "../workflow" },
		"approval": func(v *SubprocessInvocationRequest) { v.Resume.ApprovalID = "" },
		"gate":     func(v *SubprocessInvocationRequest) { v.Resume.GateStepID = "implement" },
		"decision": func(v *SubprocessInvocationRequest) { v.Resume.Decision = "publish" },
		"revision": func(v *SubprocessInvocationRequest) { v.Resume.ApprovalRevision = 0 },
		"attempt":  func(v *SubprocessInvocationRequest) { v.Resume.Manifest.AttemptID = v.Command.AttemptID },
		"generation": func(v *SubprocessInvocationRequest) {
			v.Resume.Manifest.Generation = "generation-002"
		},
		"digest": func(v *SubprocessInvocationRequest) { v.Resume.Archive[0] ^= 0xff },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			candidate := base
			copyResume := *base.Resume
			copyResume.Archive = append([]byte(nil), base.Resume.Archive...)
			candidate.Resume = &copyResume
			mutate(&candidate)
			if _, err := EncodeSubprocessInvocationRequest(candidate); err == nil {
				t.Fatal("accepted invalid resume request")
			}
		})
	}
}

func TestDecodeSubprocessInvocationWaitingResponseVerifiesCheckpointAndSnapshotPins(t *testing.T) {
	expected := subprocessInvocationRequestFixture()
	expected.Mode = SubprocessInvocationStart
	expected.SourceArchive = []byte("trusted source")
	expected.SourceSHA256 = digestHex(expected.SourceArchive)
	archive := []byte("paused workflow checkpoint")
	manifest := checkpointManifestFor(expected, expected.Command.AttemptID, expected.Command.Generation, archive)
	snapshot := SubprocessSnapshot{SchemaVersion: 1, TenantID: expected.Command.TenantID, RunID: expected.Command.WorkloadRunID,
		AttemptID: expected.Command.AttemptID, Generation: expected.Command.Generation, Revision: 4,
		Subprocess: SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1", State: ProcessWaiting, CurrentStep: "review-spec",
		Approval:  &SubprocessApproval{ID: "approval_1", Revision: 4, Summary: "Review the generated specification"},
		UpdatedAt: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)}
	response := subprocessResponseEnvelope{SchemaVersion: SubprocessProtocolVersion, Attempt: subprocessAttemptPins(expected),
		WorkflowRunID: "workflow_1", Snapshot: snapshot, Manifest: &manifest,
		ArchiveSHA256: digestHex(archive), Archive: base64.StdEncoding.EncodeToString(archive)}
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSubprocessInvocationResponse(body, expected)
	if err != nil || got.WorkflowRunID != "workflow_1" || got.Snapshot.WorkflowRunID != "workflow_1" || got.Snapshot.Approval == nil || string(got.Archive) != string(archive) {
		t.Fatalf("decoded result = %+v, err=%v", got, err)
	}
	response.Attempt.Generation++
	body, _ = json.Marshal(response)
	if _, err := DecodeSubprocessInvocationResponse(body, expected); err == nil {
		t.Fatal("accepted response for a different attempt generation")
	}
	response.Attempt = subprocessAttemptPins(expected)
	response.ArchiveSHA256 = strings.Repeat("0", 64)
	body, _ = json.Marshal(response)
	if _, err := DecodeSubprocessInvocationResponse(body, expected); err == nil {
		t.Fatal("accepted a mismatched checkpoint digest")
	}
	response.ArchiveSHA256 = digestHex(archive)
	response.Manifest.SourceSHA256 = strings.Repeat("0", 64)
	body, _ = json.Marshal(response)
	if _, err := DecodeSubprocessInvocationResponse(body, expected); err == nil {
		t.Fatal("accepted a checkpoint from a different source digest")
	}
}

func subprocessInvocationRequestFixture() SubprocessInvocationRequest {
	return SubprocessInvocationRequest{Subprocess: SubprocessSpec{Type: "speckit", Version: "1"},
		Command: workloadjournal.Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_2",
			Generation: 2, ResourcePlaneID: "rp_1", IdempotencyToken: "token_2"}, RepositoryID: 42,
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: strings.Repeat("a", 64), Task: "implement the issue"}
}

func checkpointManifestFor(request SubprocessInvocationRequest, attemptID string, generation int64, archive []byte) CheckpointManifest {
	digest := sha256.Sum256(archive)
	return CheckpointManifest{SchemaVersion: 2, TenantID: request.Command.TenantID, RunID: request.Command.WorkloadRunID,
		AttemptID: attemptID, Generation: fmt.Sprintf("generation-%03d", generation),
		Subprocess: SubprocessSpec{Type: "speckit", Version: "1"}, CommitSHA: request.CommitSHA,
		SourceSHA256: request.SourceSHA256, ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive))}
}

func digestHex(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
