package workloadagentcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	subprocessStateID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	subprocessStateStep   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	subprocessStateDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

const (
	maxSubprocessSnapshotBytes = 1 << 20
	maxSubprocessArtifacts     = 128
	maxSubprocessApprovalText  = 1024
	maxSubprocessArtifactSize  = 100 << 20
)

var ErrSubprocessSnapshot = errors.New("Subprocess state snapshot is invalid")

// SubprocessSnapshot is the versioned, attempt-bound summary persisted beside
// a checkpoint. It intentionally contains no checkpoint reference, S3 key,
// artifact storage reference, prompt, or raw agent error. DSQL may retain the
// immutable object reference and current revision, but this object remains the
// source of Subprocess progress and approval metadata.
type SubprocessSnapshot struct {
	SchemaVersion int                  `json:"schema_version"`
	TenantID      string               `json:"tenant_id"`
	RunID         string               `json:"run_id"`
	AttemptID     string               `json:"attempt_id"`
	Generation    int64                `json:"generation"`
	Revision      int64                `json:"revision"`
	Subprocess    SubprocessStateSpec  `json:"subprocess"`
	WorkflowRunID string               `json:"workflow_run_id,omitempty"`
	State         ProcessState         `json:"state"`
	CurrentStep   string               `json:"current_step,omitempty"`
	Artifacts     []SubprocessArtifact `json:"artifacts,omitempty"`
	Approval      *SubprocessApproval  `json:"approval,omitempty"`
	ErrorCode     string               `json:"error_code,omitempty"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

type SubprocessStateSpec struct {
	Type    string `json:"type"`
	Version string `json:"version"`
}

// SubprocessArtifact contains display and integrity metadata only. The
// authorized artifact ticket API resolves the private storage object later.
type SubprocessArtifact struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Redacted  bool   `json:"redacted"`
}

type SubprocessApproval struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Summary  string `json:"summary"`
}

// SubprocessSnapshotRef is a content-addressed immutable S3/filesystem object
// reference. It is safe to store in DSQL; it contains no bucket or object key.
type SubprocessSnapshotRef struct {
	TenantID       string `json:"tenant_id"`
	RunID          string `json:"run_id"`
	AttemptID      string `json:"attempt_id"`
	SubprocessType string `json:"subprocess_type"`
	Generation     int64  `json:"generation"`
	Revision       int64  `json:"revision"`
	SHA256         string `json:"sha256"`
}

type SubprocessSnapshotStore interface {
	Save(context.Context, SubprocessSnapshot) (SubprocessSnapshotRef, error)
	Load(context.Context, SubprocessSnapshotRef) (SubprocessSnapshot, error)
	Delete(context.Context, SubprocessSnapshotRef) error
}

func (r SubprocessSnapshotRef) Validate() error {
	if !subprocessStateID.MatchString(r.TenantID) || !subprocessStateID.MatchString(r.RunID) ||
		!subprocessStateID.MatchString(r.AttemptID) || (r.SubprocessType != "direct" && r.SubprocessType != "speckit") ||
		r.Generation < 1 || r.Revision < 1 || !subprocessStateDigest.MatchString(r.SHA256) {
		return ErrSubprocessSnapshot
	}
	return nil
}

// ValidSubprocessApprovalID validates the opaque approval identifier accepted
// by Hako's decision endpoint.
func ValidSubprocessApprovalID(value string) bool { return subprocessStateID.MatchString(value) }

func DecodeSubprocessSnapshotRef(data []byte) (SubprocessSnapshotRef, error) {
	var ref SubprocessSnapshotRef
	if len(data) == 0 || len(data) > 4096 || rejectDuplicateJSONFields(data) != nil {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&ref) != nil || decoder.Decode(new(any)) != io.EOF || ref.Validate() != nil {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	return ref, nil
}

// Validate checks the complete public-safe snapshot contract before storing,
// returning, or acting on a workflow state object.
func (s SubprocessSnapshot) Validate() error {
	if s.SchemaVersion != 1 || !subprocessStateID.MatchString(s.TenantID) || !subprocessStateID.MatchString(s.RunID) ||
		!subprocessStateID.MatchString(s.AttemptID) || s.Generation < 1 || s.Revision < 1 ||
		(s.Subprocess.Type != "direct" && s.Subprocess.Type != "speckit") || s.Subprocess.Version != "1" ||
		(s.State != ProcessRunning && s.State != ProcessWaiting && s.State != ProcessDone && s.State != ProcessFailed && s.State != ProcessCancelled) ||
		s.UpdatedAt.IsZero() || s.UpdatedAt.Location() != time.UTC || len(s.Artifacts) > maxSubprocessArtifacts {
		return ErrSubprocessSnapshot
	}
	if s.CurrentStep != "" && !subprocessStateStep.MatchString(s.CurrentStep) {
		return ErrSubprocessSnapshot
	}
	if (s.Subprocess.Type == "speckit" && !workflowRunIDPattern.MatchString(s.WorkflowRunID)) ||
		(s.Subprocess.Type != "speckit" && s.WorkflowRunID != "") {
		return ErrSubprocessSnapshot
	}
	if (s.State == ProcessWaiting) != (s.Approval != nil) || (s.Approval != nil && s.Subprocess.Type != "speckit") {
		return ErrSubprocessSnapshot
	}
	if s.Approval != nil && (s.Approval.Revision != s.Revision || !subprocessStateID.MatchString(s.Approval.ID) ||
		strings.TrimSpace(s.Approval.Summary) == "" || !utf8.ValidString(s.Approval.Summary) || len(s.Approval.Summary) > maxSubprocessApprovalText) {
		return ErrSubprocessSnapshot
	}
	if (s.State == ProcessFailed) != (s.ErrorCode != "") || (s.ErrorCode != "" && !validSubprocessErrorCode(s.ErrorCode)) {
		return ErrSubprocessSnapshot
	}
	seen := make(map[string]struct{}, len(s.Artifacts))
	for _, artifact := range s.Artifacts {
		if !subprocessStateID.MatchString(artifact.ID) || !validSubprocessArtifactName(artifact.Name) || !validSubprocessArtifactKind(artifact.Kind) ||
			artifact.SizeBytes < 0 || artifact.SizeBytes > maxSubprocessArtifactSize || !subprocessStateDigest.MatchString(artifact.SHA256) {
			return ErrSubprocessSnapshot
		}
		if _, duplicate := seen[artifact.ID]; duplicate {
			return ErrSubprocessSnapshot
		}
		seen[artifact.ID] = struct{}{}
	}
	return nil
}

// EncodeSubprocessSnapshot returns a bounded canonical JSON encoding suitable
// for immutable S3 history objects. Revision changes therefore change Digest.
func EncodeSubprocessSnapshot(snapshot SubprocessSnapshot) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil || len(encoded) > maxSubprocessSnapshotBytes {
		return nil, ErrSubprocessSnapshot
	}
	return encoded, nil
}

func DecodeSubprocessSnapshot(encoded []byte) (SubprocessSnapshot, error) {
	var snapshot SubprocessSnapshot
	if len(encoded) == 0 || len(encoded) > maxSubprocessSnapshotBytes || rejectDuplicateJSONFields(encoded) != nil {
		return snapshot, ErrSubprocessSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&snapshot) != nil || decoder.Decode(new(any)) != io.EOF || snapshot.Validate() != nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	return snapshot, nil
}

func (s SubprocessSnapshot) SHA256() (string, error) {
	encoded, err := EncodeSubprocessSnapshot(s)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func validSubprocessArtifactKind(kind string) bool {
	switch kind {
	case "logs", "test_report", "coverage", "sbom", "binary", "container_image", "agent_changes", "other":
		return true
	default:
		return false
	}
}

func validSubprocessErrorCode(code string) bool {
	switch code {
	case "subprocess_failed", "subprocess_start_failed", "subprocess_invalid_state", "subprocess_unsupported",
		"checkpoint_invalid", "checkpoint_restore_failed", "agentcore_invocation_unknown", "job_timeout",
		"agentcore_artifact_failed":
		return true
	default:
		return false
	}
}

func validSubprocessArtifactName(name string) bool {
	if strings.TrimSpace(name) == "" || len(name) > 128 || !utf8.ValidString(name) ||
		strings.ContainsAny(name, "\\\r\n\x00") || path.IsAbs(name) || path.Clean(name) != name {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	return true
}
