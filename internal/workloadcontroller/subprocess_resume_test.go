package workloadcontroller

import (
	"context"
	"errors"
	"testing"

	"github.com/mo3789530/hako/internal/workloadagentcore"
)

func TestBuildSubprocessResumeRequestBindsApprovedPriorCheckpointToFreshAttempt(t *testing.T) {
	base, result := pausedSubprocessResultFixture()
	checks := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	handoff, err := PersistPausedSubprocessResult(context.Background(), checks, snapshots, base, result)
	if err != nil {
		t.Fatal(err)
	}
	base.Command.AttemptID = "attempt_2"
	base.Command.Generation = 2
	material := SubprocessResumeMaterial{Snapshot: handoff.Snapshot, SnapshotRef: handoff.SnapshotRef,
		Manifest: handoff.Manifest, Checkpoint: handoff.Checkpoint, Archive: result.Archive, Decision: "approve"}
	request, err := BuildSubprocessResumeRequest(base, material)
	if err != nil {
		t.Fatal(err)
	}
	if request.Mode != workloadagentcore.SubprocessInvocationResume || request.Resume == nil ||
		request.Resume.WorkflowRunID != result.WorkflowRunID || request.Resume.GateStepID != "review-spec" ||
		request.Resume.ApprovalID != "approval_1" || request.Resume.Decision != "approve" ||
		len(request.SourceArchive) != 0 || request.Command.AttemptID != "attempt_2" {
		t.Fatalf("resume request was not bound correctly: %+v", request)
	}
	brokerRequest, err := ResolveSubprocessResumeRequest(context.Background(), fixedSubprocessResumeBroker{material: material}, base)
	if err != nil || brokerRequest.Resume == nil || brokerRequest.Resume.ApprovalID != "approval_1" {
		t.Fatalf("broker resume resolution = %+v err=%v", brokerRequest, err)
	}
	if _, err := ResolveSubprocessResumeRequest(context.Background(), fixedSubprocessResumeBroker{err: errors.New("decision unavailable")}, base); err == nil {
		t.Fatal("resume proceeded without an authoritative broker decision")
	}
}

type fixedSubprocessResumeBroker struct {
	material SubprocessResumeMaterial
	err      error
}

func (b fixedSubprocessResumeBroker) ResolveApprovedSubprocessResume(context.Context,
	workloadagentcore.SubprocessInvocationRequest) (SubprocessResumeMaterial, error) {
	return b.material, b.err
}

func TestBuildSubprocessResumeRequestRejectsStaleOrMismatchedBrokerMaterial(t *testing.T) {
	base, result := pausedSubprocessResultFixture()
	checks := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	handoff, err := PersistPausedSubprocessResult(context.Background(), checks, snapshots, base, result)
	if err != nil {
		t.Fatal(err)
	}
	base.Command.AttemptID = "attempt_2"
	base.Command.Generation = 2
	valid := SubprocessResumeMaterial{Snapshot: handoff.Snapshot, SnapshotRef: handoff.SnapshotRef,
		Manifest: handoff.Manifest, Checkpoint: handoff.Checkpoint, Archive: result.Archive, Decision: "approve"}
	mutations := map[string]func(*SubprocessResumeMaterial){
		"decision":           func(m *SubprocessResumeMaterial) { m.Decision = "publish" },
		"snapshot revision":  func(m *SubprocessResumeMaterial) { m.SnapshotRef.Revision++ },
		"checkpoint attempt": func(m *SubprocessResumeMaterial) { m.Checkpoint.AttemptID = "attempt_2" },
		"archive digest":     func(m *SubprocessResumeMaterial) { m.Archive[0] ^= 0xff },
		"current gate":       func(m *SubprocessResumeMaterial) { m.Snapshot.CurrentStep = "implement" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			candidate.Archive = append([]byte(nil), valid.Archive...)
			mutate(&candidate)
			if _, err := BuildSubprocessResumeRequest(base, candidate); err == nil {
				t.Fatal("accepted mismatched broker material")
			}
		})
	}
}
