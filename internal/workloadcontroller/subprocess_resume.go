package workloadcontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/mo3789530/hako/internal/workloadagentcore"
)

var ErrSubprocessResumeMaterial = errors.New("approved Subprocess resume material is unavailable or stale")

// SubprocessResumeMaterial is returned by the trusted Control Plane checkpoint
// broker for one newly scheduled attempt. The caller must resolve it from the
// current DSQL approval decision; queue messages are not authoritative.
type SubprocessResumeMaterial struct {
	Snapshot    workloadagentcore.SubprocessSnapshot    `json:"snapshot"`
	SnapshotRef workloadagentcore.SubprocessSnapshotRef `json:"snapshot_ref"`
	Manifest    workloadagentcore.CheckpointManifest    `json:"manifest"`
	Checkpoint  workloadagentcore.CheckpointRef         `json:"checkpoint_ref"`
	Archive     []byte                                  `json:"archive"`
	Decision    string                                  `json:"decision"`
}

type SubprocessResumeBroker interface {
	ResolveApprovedSubprocessResume(context.Context, workloadagentcore.SubprocessInvocationRequest) (SubprocessResumeMaterial, error)
}

func ResolveSubprocessResumeRequest(ctx context.Context, broker SubprocessResumeBroker,
	base workloadagentcore.SubprocessInvocationRequest) (workloadagentcore.SubprocessInvocationRequest, error) {
	if ctx == nil || ctx.Err() != nil || broker == nil {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	material, err := broker.ResolveApprovedSubprocessResume(ctx, base)
	if err != nil {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	return BuildSubprocessResumeRequest(base, material)
}

// BuildSubprocessResumeRequest binds the broker's approved checkpoint to a
// fresh attempt. It checks the stored immutable refs and snapshot before
// producing the protocol-v2 resume envelope.
func BuildSubprocessResumeRequest(base workloadagentcore.SubprocessInvocationRequest,
	material SubprocessResumeMaterial) (workloadagentcore.SubprocessInvocationRequest, error) {
	_, manifestErr := material.Manifest.JSON()
	if base.Subprocess.Type != "speckit" || base.Mode != workloadagentcore.SubprocessInvocationStart ||
		base.Command.Generation < 2 || material.Snapshot.Validate() != nil ||
		material.Snapshot.State != workloadagentcore.ProcessWaiting || material.Snapshot.Approval == nil ||
		material.Snapshot.WorkflowRunID == "" || material.Snapshot.TenantID != base.Command.TenantID ||
		material.Snapshot.RunID != base.Command.WorkloadRunID || material.Snapshot.AttemptID == base.Command.AttemptID ||
		material.Snapshot.Generation >= base.Command.Generation || material.Snapshot.Subprocess.Type != base.Subprocess.Type ||
		material.Snapshot.Subprocess.Version != base.Subprocess.Version || manifestErr != nil ||
		material.Manifest.TenantID != base.Command.TenantID || material.Manifest.RunID != base.Command.WorkloadRunID ||
		material.Manifest.AttemptID != material.Snapshot.AttemptID || material.Manifest.Generation != generationName(material.Snapshot.Generation) ||
		material.Manifest.Subprocess.Type != base.Subprocess.Type || material.Manifest.Subprocess.Version != base.Subprocess.Version ||
		material.Manifest.CommitSHA != base.CommitSHA || material.Manifest.SourceSHA256 != base.SourceSHA256 ||
		material.Manifest.ArchiveBytes != int64(len(material.Archive)) ||
		len(material.Archive) == 0 || material.Checkpoint.TenantID != base.Command.TenantID ||
		material.Checkpoint.RunID != base.Command.WorkloadRunID || material.Checkpoint.AttemptID != material.Manifest.AttemptID ||
		material.Checkpoint.Generation != material.Manifest.Generation || material.SnapshotRef.TenantID != material.Snapshot.TenantID ||
		material.SnapshotRef.RunID != material.Snapshot.RunID || material.SnapshotRef.AttemptID != material.Snapshot.AttemptID ||
		material.SnapshotRef.Generation != material.Snapshot.Generation || material.SnapshotRef.Revision != material.Snapshot.Revision ||
		material.SnapshotRef.SubprocessType != material.Snapshot.Subprocess.Type || material.SnapshotRef.Validate() != nil ||
		(material.Decision != "approve" && material.Decision != "reject") ||
		material.Snapshot.Approval.Revision != material.Snapshot.Revision {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	if _, err := material.Checkpoint.JSON(); err != nil {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	manifestDigest, err := material.Manifest.SHA256()
	if err != nil || manifestDigest != material.Checkpoint.ManifestSHA256 {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	snapshotDigest, err := material.Snapshot.SHA256()
	if err != nil || snapshotDigest != material.SnapshotRef.SHA256 {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	archiveDigest := sha256.Sum256(material.Archive)
	if hex.EncodeToString(archiveDigest[:]) != material.Manifest.ArchiveSHA256 {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	gate := strings.ReplaceAll(material.Snapshot.CurrentStep, "_", "-")
	if gate != "review-spec" && gate != "review-plan" {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	resume := base
	resume.Mode = workloadagentcore.SubprocessInvocationResume
	resume.SourceArchive = nil
	resume.Resume = &workloadagentcore.SubprocessResumeInput{WorkflowRunID: material.Snapshot.WorkflowRunID,
		GateStepID: gate, ApprovalID: material.Snapshot.Approval.ID, ApprovalRevision: material.Snapshot.Approval.Revision,
		Decision: material.Decision, Manifest: material.Manifest, Archive: append([]byte(nil), material.Archive...)}
	if _, err := workloadagentcore.EncodeSubprocessInvocationRequest(resume); err != nil {
		return workloadagentcore.SubprocessInvocationRequest{}, ErrSubprocessResumeMaterial
	}
	return resume, nil
}
