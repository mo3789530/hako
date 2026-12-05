package workloadcontroller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

var ErrSubprocessHandoff = errors.New("AgentCore Subprocess result could not be persisted safely")

// SubprocessHandoff is the bounded metadata-only result sent to the Control
// Plane after the Resource Plane has persisted both immutable objects. The
// checkpoint archive itself never crosses this boundary.
type SubprocessHandoff struct {
	Attempt     workloadagentcore.SubprocessInvocationPins `json:"attempt"`
	Manifest    workloadagentcore.CheckpointManifest       `json:"checkpoint_manifest"`
	Checkpoint  workloadagentcore.CheckpointRef            `json:"checkpoint_ref"`
	Snapshot    workloadagentcore.SubprocessSnapshot       `json:"snapshot"`
	SnapshotRef workloadagentcore.SubprocessSnapshotRef    `json:"snapshot_ref"`
}

// SubprocessHandoffReference is the bounded journal checkpoint for a pending
// Control Plane handoff. The immutable objects remain in S3; the Resource Plane
// journal stores only these opaque, attempt-scoped references and pins.
type SubprocessHandoffReference struct {
	Attempt     workloadagentcore.SubprocessInvocationPins `json:"attempt"`
	Checkpoint  workloadagentcore.CheckpointRef            `json:"checkpoint_ref"`
	SnapshotRef workloadagentcore.SubprocessSnapshotRef    `json:"snapshot_ref"`
}

func (reference SubprocessHandoffReference) JSON() ([]byte, error) {
	if _, err := reference.Checkpoint.JSON(); err != nil || reference.SnapshotRef.Validate() != nil ||
		reference.Attempt.TenantID != reference.Checkpoint.TenantID || reference.Attempt.RunID != reference.Checkpoint.RunID ||
		reference.Attempt.AttemptID != reference.Checkpoint.AttemptID || reference.Attempt.Generation < 1 ||
		reference.Attempt.Generation != reference.SnapshotRef.Generation || reference.SnapshotRef.TenantID != reference.Attempt.TenantID ||
		reference.SnapshotRef.RunID != reference.Attempt.RunID || reference.SnapshotRef.AttemptID != reference.Attempt.AttemptID ||
		reference.SnapshotRef.SubprocessType != "speckit" || reference.Checkpoint.Generation != generationName(reference.Attempt.Generation) {
		return nil, ErrSubprocessHandoff
	}
	encoded, err := json.Marshal(reference)
	if err != nil || len(encoded) > 8192 {
		return nil, ErrSubprocessHandoff
	}
	return encoded, nil
}

func DecodeSubprocessHandoffReference(encoded []byte) (SubprocessHandoffReference, error) {
	var reference SubprocessHandoffReference
	if len(encoded) == 0 || len(encoded) > 8192 {
		return reference, ErrSubprocessHandoff
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&reference) != nil || decoder.Decode(new(any)) != io.EOF {
		return SubprocessHandoffReference{}, ErrSubprocessHandoff
	}
	if _, err := reference.JSON(); err != nil {
		return SubprocessHandoffReference{}, ErrSubprocessHandoff
	}
	return reference, nil
}

func LoadSubprocessHandoff(ctx context.Context, reference SubprocessHandoffReference,
	checkpoints workloadagentcore.CheckpointStore, snapshots workloadagentcore.SubprocessSnapshotStore) (SubprocessHandoff, error) {
	if ctx == nil || ctx.Err() != nil || checkpoints == nil || snapshots == nil {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	if _, err := reference.JSON(); err != nil {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	manifestReader, ok := checkpoints.(workloadagentcore.CheckpointManifestReader)
	if !ok {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	manifest, err := manifestReader.ReadManifest(ctx, reference.Checkpoint)
	if err != nil || manifest.CommitSHA != reference.Attempt.CommitSHA || manifest.SourceSHA256 != reference.Attempt.SourceSHA256 ||
		manifest.TenantID != reference.Attempt.TenantID || manifest.RunID != reference.Attempt.RunID ||
		manifest.AttemptID != reference.Attempt.AttemptID || manifest.Generation != reference.Checkpoint.Generation ||
		manifest.Subprocess.Type != "speckit" || manifest.Subprocess.Version != "1" {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	manifestDigest, err := manifest.SHA256()
	if err != nil || manifestDigest != reference.Checkpoint.ManifestSHA256 {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	snapshot, err := snapshots.Load(ctx, reference.SnapshotRef)
	if err != nil || snapshot.Validate() != nil || snapshot.State != workloadagentcore.ProcessWaiting || snapshot.Approval == nil ||
		snapshot.TenantID != reference.Attempt.TenantID || snapshot.RunID != reference.Attempt.RunID ||
		snapshot.AttemptID != reference.Attempt.AttemptID || snapshot.Generation != reference.Attempt.Generation ||
		snapshot.Subprocess.Type != "speckit" || snapshot.Subprocess.Version != "1" {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	snapshotDigest, err := snapshot.SHA256()
	if err != nil || snapshotDigest != reference.SnapshotRef.SHA256 {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	return SubprocessHandoff{Attempt: reference.Attempt, Manifest: manifest, Checkpoint: reference.Checkpoint,
		Snapshot: snapshot, SnapshotRef: reference.SnapshotRef}, nil
}

// PersistPausedSubprocessResult stores a protocol-v2 pause before returning a
// reference-only handoff. Immutable writes are safe to retry; an adoption
// failure leaves unreferenced objects for the configured cleanup policy.
func PersistPausedSubprocessResult(ctx context.Context, checkpoints workloadagentcore.CheckpointStore,
	snapshots workloadagentcore.SubprocessSnapshotStore, input workloadagentcore.SubprocessInvocationRequest,
	result workloadagentcore.SubprocessInvocationResult) (SubprocessHandoff, error) {
	if ctx == nil || ctx.Err() != nil || checkpoints == nil || snapshots == nil || input.Mode != workloadagentcore.SubprocessInvocationStart ||
		input.Command.TenantID == "" || input.Command.WorkloadRunID == "" || input.Command.AttemptID == "" ||
		result.Snapshot.State != workloadagentcore.ProcessWaiting || result.Manifest == nil || len(result.Archive) == 0 ||
		result.Attempt != workloadagentcore.SubprocessInvocationPinsFromRequest(input) || result.Snapshot.TenantID != input.Command.TenantID ||
		result.Snapshot.RunID != input.Command.WorkloadRunID || result.Snapshot.AttemptID != input.Command.AttemptID ||
		result.Snapshot.Generation != input.Command.Generation || result.Snapshot.WorkflowRunID != result.WorkflowRunID ||
		result.Snapshot.Revision < 1 || result.Snapshot.Validate() != nil {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	if _, err := workloadagentcore.EncodeSubprocessInvocationRequest(input); err != nil || !validWorkflowRunID(result.WorkflowRunID) {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	manifest := *result.Manifest
	if _, err := manifest.JSON(); err != nil || manifest.TenantID != result.Snapshot.TenantID || manifest.RunID != result.Snapshot.RunID ||
		manifest.AttemptID != result.Snapshot.AttemptID || manifest.Generation != generationName(result.Snapshot.Generation) ||
		manifest.Subprocess.Type != result.Snapshot.Subprocess.Type || manifest.Subprocess.Version != result.Snapshot.Subprocess.Version {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	checkpointRef, err := checkpoints.Save(ctx, workloadagentcore.SaveCheckpointRequest{Manifest: manifest, Archive: result.Archive})
	if err != nil || checkpointRef.TenantID != manifest.TenantID || checkpointRef.RunID != manifest.RunID ||
		checkpointRef.AttemptID != manifest.AttemptID || checkpointRef.Generation != manifest.Generation {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	manifestDigest, err := manifest.SHA256()
	if err != nil || checkpointRef.ManifestSHA256 != manifestDigest {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	snapshotRef, err := snapshots.Save(ctx, result.Snapshot)
	if err != nil || snapshotRef.TenantID != result.Snapshot.TenantID || snapshotRef.RunID != result.Snapshot.RunID ||
		snapshotRef.AttemptID != result.Snapshot.AttemptID || snapshotRef.Generation != result.Snapshot.Generation ||
		snapshotRef.Revision != result.Snapshot.Revision || snapshotRef.SubprocessType != result.Snapshot.Subprocess.Type {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	snapshotDigest, err := result.Snapshot.SHA256()
	_, checkpointRefErr := checkpointRef.JSON()
	if err != nil || snapshotRef.SHA256 != snapshotDigest || checkpointRefErr != nil || snapshotRef.Validate() != nil {
		return SubprocessHandoff{}, ErrSubprocessHandoff
	}
	return SubprocessHandoff{Attempt: result.Attempt, Manifest: manifest, Checkpoint: checkpointRef,
		Snapshot: result.Snapshot, SnapshotRef: snapshotRef}, nil
}

func validWorkflowRunID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') && !(char >= '0' && char <= '9') && char != '_' && char != '-' {
			return false
		}
	}
	return true
}

// AdoptHandoff is the Control Plane receiver for the metadata-only handoff. It
// reads each immutable object through its trusted store, validates the content
// against the submitted references, and only then performs the DSQL fence.
func (a *PausedProcessCheckpointAdopter) AdoptHandoff(ctx context.Context, handoff SubprocessHandoff,
	adoption workloads.PausedProcessAdoption) error {
	_, manifestErr := handoff.Manifest.JSON()
	if a == nil || a.Pool == nil || a.Checkpoints == nil || a.Snapshots == nil || ctx == nil || ctx.Err() != nil ||
		handoff.Snapshot.Validate() != nil || handoff.Snapshot.State != workloadagentcore.ProcessWaiting || handoff.Snapshot.Approval == nil ||
		manifestErr != nil || handoff.Manifest.TenantID != handoff.Snapshot.TenantID ||
		handoff.Manifest.RunID != handoff.Snapshot.RunID || handoff.Manifest.AttemptID != handoff.Snapshot.AttemptID ||
		handoff.Manifest.Generation != generationName(handoff.Snapshot.Generation) ||
		handoff.Manifest.Subprocess.Type != handoff.Snapshot.Subprocess.Type || handoff.Manifest.Subprocess.Version != handoff.Snapshot.Subprocess.Version ||
		handoff.Attempt.TenantID != handoff.Snapshot.TenantID || handoff.Attempt.RunID != handoff.Snapshot.RunID ||
		handoff.Attempt.AttemptID != handoff.Snapshot.AttemptID || handoff.Attempt.Generation != handoff.Snapshot.Generation ||
		handoff.Attempt.CommitSHA != handoff.Manifest.CommitSHA || handoff.Checkpoint.TenantID != handoff.Snapshot.TenantID ||
		handoff.Checkpoint.RunID != handoff.Snapshot.RunID || handoff.Checkpoint.AttemptID != handoff.Snapshot.AttemptID ||
		handoff.Checkpoint.Generation != handoff.Manifest.Generation || handoff.SnapshotRef.TenantID != handoff.Snapshot.TenantID ||
		handoff.SnapshotRef.RunID != handoff.Snapshot.RunID || handoff.SnapshotRef.AttemptID != handoff.Snapshot.AttemptID ||
		handoff.SnapshotRef.Generation != handoff.Snapshot.Generation || handoff.SnapshotRef.Revision != handoff.Snapshot.Revision ||
		handoff.SnapshotRef.SubprocessType != handoff.Snapshot.Subprocess.Type || adoption.SnapshotRevision != handoff.Snapshot.Revision ||
		string(adoption.Checkpoint.TenantID) != handoff.Snapshot.TenantID || string(adoption.Checkpoint.RunID) != handoff.Snapshot.RunID ||
		adoption.Checkpoint.AttemptID != handoff.Snapshot.AttemptID || adoption.Checkpoint.Generation != handoff.Snapshot.Generation ||
		adoption.Checkpoint.SubprocessType != "speckit" || adoption.Checkpoint.SubprocessVersion != "1" {
		return ErrSubprocessHandoff
	}
	manifestDigest, err := handoff.Manifest.SHA256()
	_, checkpointErr := handoff.Checkpoint.JSON()
	if err != nil || manifestDigest != handoff.Checkpoint.ManifestSHA256 || checkpointErr != nil || handoff.SnapshotRef.Validate() != nil {
		return ErrSubprocessHandoff
	}
	storedSnapshot, err := a.Snapshots.Load(ctx, handoff.SnapshotRef)
	snapshotDigest, digestErr := handoff.Snapshot.SHA256()
	if err != nil || digestErr != nil || handoff.SnapshotRef.SHA256 != snapshotDigest || !sameHandoffSnapshot(storedSnapshot, handoff.Snapshot) {
		return ErrSubprocessHandoff
	}
	verifyDir, err := os.MkdirTemp("", "hako-paused-checkpoint-*")
	if err != nil {
		return ErrSubprocessHandoff
	}
	defer os.RemoveAll(verifyDir)
	archivePath := filepath.Join(verifyDir, "checkpoint.tar.zst")
	if err := a.Checkpoints.Restore(ctx, handoff.Checkpoint, archivePath); err != nil {
		return ErrSubprocessHandoff
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil || int64(len(archive)) != handoff.Manifest.ArchiveBytes {
		return ErrSubprocessHandoff
	}
	digest := sha256.Sum256(archive)
	if hex.EncodeToString(digest[:]) != handoff.Manifest.ArchiveSHA256 {
		return ErrSubprocessHandoff
	}
	checkpointJSON, err := handoff.Checkpoint.JSON()
	if err != nil {
		return ErrSubprocessHandoff
	}
	snapshotJSON, err := json.Marshal(handoff.SnapshotRef)
	if err != nil {
		return ErrSubprocessHandoff
	}
	if adoption.Checkpoint.Now.IsZero() {
		if a.Now == nil {
			adoption.Checkpoint.Now = time.Now().UTC()
		} else {
			adoption.Checkpoint.Now = a.Now().UTC()
		}
	}
	adoption.Checkpoint.Reference = string(checkpointJSON)
	adoption.SnapshotReference = string(snapshotJSON)
	_, err = transaction.Within(ctx, a.Pool, a.Policy, func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, workloads.AdoptPausedProcess(ctx, tx, adoption)
	})
	if err != nil {
		return ErrSubprocessHandoff
	}
	return nil
}

func sameHandoffSnapshot(left, right workloadagentcore.SubprocessSnapshot) bool {
	leftBytes, leftErr := json.Marshal(left)
	rightBytes, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && bytes.Equal(leftBytes, rightBytes)
}
