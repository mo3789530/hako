package workloadagentcore

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mo3789530/hako/internal/workloadjournal"
)

const (
	SubprocessProtocolVersion      = 2
	maxSubprocessCheckpointBytes   = 8 << 20
	maxSubprocessProtocolBodyBytes = 12 << 20
	maxSubprocessProtocolTaskBytes = 64 << 10
)

var (
	ErrSubprocessProtocol = errors.New("AgentCore Subprocess response does not match the current attempt")
	workflowRunIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

type SubprocessInvocationMode string

const (
	SubprocessInvocationStart  SubprocessInvocationMode = "start"
	SubprocessInvocationResume SubprocessInvocationMode = "resume"
)

// SubprocessInvocationRequest is protocol v2. It is separate from the existing
// Direct proposal envelope so the proposal contract remains backward
// compatible while checkpoint-backed workflows are introduced.
type SubprocessInvocationRequest struct {
	Subprocess    SubprocessSpec
	Command       workloadjournal.Command
	RepositoryID  int64
	CommitSHA     string
	SourceSHA256  string
	Task          string
	SourceArchive []byte
	Mode          SubprocessInvocationMode
	Resume        *SubprocessResumeInput
}

type SubprocessResumeInput struct {
	WorkflowRunID    string
	GateStepID       string
	ApprovalID       string
	ApprovalRevision int64
	Decision         string
	Manifest         CheckpointManifest
	Archive          []byte
}

type SubprocessInvocationResult struct {
	Attempt       SubprocessInvocationPins
	WorkflowRunID string
	Snapshot      SubprocessSnapshot
	Manifest      *CheckpointManifest
	Archive       []byte
}

// SubprocessInvocationPins binds a Runtime result to one immutable attempt.
type SubprocessInvocationPins struct {
	TenantID        string `json:"tenant_id"`
	RunID           string `json:"run_id"`
	AttemptID       string `json:"attempt_id"`
	ResourcePlaneID string `json:"resource_plane_id"`
	Generation      int64  `json:"generation"`
	RepositoryID    int64  `json:"repository_id"`
	CommitSHA       string `json:"commit_sha"`
	SourceSHA256    string `json:"source_sha256"`
}

type subprocessRequestEnvelope struct {
	SchemaVersion int                       `json:"schema_version"`
	Subprocess    subprocessRequestSpec     `json:"subprocess"`
	Attempt       runtimeAttemptPins        `json:"attempt"`
	Mode          SubprocessInvocationMode  `json:"mode"`
	Task          string                    `json:"task"`
	SourceSHA256  string                    `json:"source_sha256"`
	SourceArchive string                    `json:"source_archive_base64,omitempty"`
	Resume        *subprocessResumeEnvelope `json:"resume,omitempty"`
}

type subprocessRequestSpec struct {
	Type    string `json:"type"`
	Version string `json:"version"`
}

type subprocessResumeEnvelope struct {
	WorkflowRunID    string             `json:"workflow_run_id"`
	GateStepID       string             `json:"gate_step_id"`
	ApprovalID       string             `json:"approval_id"`
	ApprovalRevision int64              `json:"approval_revision"`
	Decision         string             `json:"decision"`
	Manifest         CheckpointManifest `json:"manifest"`
	ArchiveSHA256    string             `json:"archive_sha256"`
	Archive          string             `json:"archive_base64"`
}

type subprocessResponseEnvelope struct {
	SchemaVersion int                 `json:"schema_version"`
	Attempt       runtimeAttemptPins  `json:"attempt"`
	WorkflowRunID string              `json:"workflow_run_id"`
	Snapshot      SubprocessSnapshot  `json:"snapshot"`
	Manifest      *CheckpointManifest `json:"checkpoint_manifest,omitempty"`
	ArchiveSHA256 string              `json:"checkpoint_sha256,omitempty"`
	Archive       string              `json:"checkpoint_archive_base64,omitempty"`
}

func EncodeSubprocessInvocationRequest(input SubprocessInvocationRequest) ([]byte, error) {
	if input.Subprocess.Type != "speckit" || (input.Subprocess.Version != "" && input.Subprocess.Version != "1") ||
		len(input.Subprocess.Config) != 0 || input.RepositoryID < 1 || !commitDigestPattern.MatchString(input.CommitSHA) ||
		!sourceDigestPattern.MatchString(input.SourceSHA256) || len(input.Task) == 0 || len(input.Task) > maxSubprocessProtocolTaskBytes ||
		!utf8.ValidString(input.Task) || strings.TrimSpace(input.Task) == "" || input.Command.Generation < 1 {
		return nil, ErrSubprocessProtocol
	}
	if _, err := SessionID(input.Command); err != nil {
		return nil, ErrSubprocessProtocol
	}
	if input.Mode == SubprocessInvocationStart {
		if input.Resume != nil || !validInvocationSource(input.SourceArchive, input.SourceSHA256) {
			return nil, ErrSubprocessProtocol
		}
	} else if input.Mode == SubprocessInvocationResume {
		if len(input.SourceArchive) != 0 || input.Resume == nil || validateSubprocessResumeInput(input, *input.Resume) != nil {
			return nil, ErrSubprocessProtocol
		}
	} else {
		return nil, ErrSubprocessProtocol
	}

	envelope := subprocessRequestEnvelope{SchemaVersion: SubprocessProtocolVersion,
		Subprocess: subprocessRequestSpec{Type: input.Subprocess.Type, Version: "1"},
		Attempt: runtimeAttemptPins{TenantID: input.Command.TenantID, RunID: input.Command.WorkloadRunID,
			AttemptID: input.Command.AttemptID, ResourcePlaneID: input.Command.ResourcePlaneID,
			Generation: input.Command.Generation, RepositoryID: input.RepositoryID,
			CommitSHA: input.CommitSHA, SourceSHA256: input.SourceSHA256},
		Mode: input.Mode, Task: input.Task, SourceSHA256: input.SourceSHA256}
	if input.Mode == SubprocessInvocationStart {
		envelope.SourceArchive = base64.StdEncoding.EncodeToString(input.SourceArchive)
	} else {
		resume := input.Resume
		envelope.Resume = &subprocessResumeEnvelope{WorkflowRunID: resume.WorkflowRunID, GateStepID: resume.GateStepID,
			ApprovalID: resume.ApprovalID, ApprovalRevision: resume.ApprovalRevision, Decision: resume.Decision,
			Manifest: resume.Manifest, ArchiveSHA256: sha256Bytes(resume.Archive),
			Archive: base64.StdEncoding.EncodeToString(resume.Archive)}
	}
	body, err := json.Marshal(envelope)
	if err != nil || len(body) == 0 || len(body) > maxInvocationBodyBytes {
		return nil, ErrSubprocessProtocol
	}
	return body, nil
}

func DecodeSubprocessInvocationResponse(data []byte, expected SubprocessInvocationRequest) (SubprocessInvocationResult, error) {
	if len(data) == 0 || len(data) > maxSubprocessProtocolBodyBytes || rejectDuplicateJSONFields(data) != nil {
		return SubprocessInvocationResult{}, ErrSubprocessProtocol
	}
	if _, err := EncodeSubprocessInvocationRequest(expected); err != nil {
		return SubprocessInvocationResult{}, ErrSubprocessProtocol
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var response subprocessResponseEnvelope
	if decoder.Decode(&response) != nil || decoder.Decode(new(any)) != io.EOF {
		return SubprocessInvocationResult{}, ErrSubprocessProtocol
	}
	// Keep the Spec Kit workflow identifier in the durable snapshot even though
	// protocol v2 carries it as a top-level result field.
	response.Snapshot.WorkflowRunID = response.WorkflowRunID
	if response.SchemaVersion != SubprocessProtocolVersion ||
		response.Attempt != subprocessAttemptPins(expected) || !workflowRunIDPattern.MatchString(response.WorkflowRunID) ||
		response.Snapshot.Validate() != nil || snapshotWithinProtocolLimit(response.Snapshot) != nil ||
		response.Snapshot.TenantID != expected.Command.TenantID ||
		response.Snapshot.RunID != expected.Command.WorkloadRunID || response.Snapshot.AttemptID != expected.Command.AttemptID ||
		response.Snapshot.Generation != expected.Command.Generation || response.Snapshot.Subprocess.Type != "speckit" ||
		response.Snapshot.Subprocess.Version != "1" {
		return SubprocessInvocationResult{}, ErrSubprocessProtocol
	}
	if expected.Mode == SubprocessInvocationResume && response.WorkflowRunID != expected.Resume.WorkflowRunID {
		return SubprocessInvocationResult{}, ErrSubprocessProtocol
	}
	result := SubprocessInvocationResult{Attempt: SubprocessInvocationPinsFromRequest(expected), WorkflowRunID: response.WorkflowRunID, Snapshot: response.Snapshot}
	if response.Snapshot.State == ProcessWaiting {
		if response.Manifest == nil || response.Archive == "" || !sourceDigestPattern.MatchString(response.ArchiveSHA256) {
			return SubprocessInvocationResult{}, ErrSubprocessProtocol
		}
		archive, err := base64.StdEncoding.Strict().DecodeString(response.Archive)
		if err != nil || len(archive) == 0 || len(archive) > maxSubprocessCheckpointBytes ||
			!validSubprocessCheckpointManifest(*response.Manifest, expected, archive, response.ArchiveSHA256) ||
			response.Manifest.AttemptID != expected.Command.AttemptID || checkpointGenerationNumber(response.Manifest.Generation) != expected.Command.Generation {
			return SubprocessInvocationResult{}, ErrSubprocessProtocol
		}
		result.Manifest, result.Archive = response.Manifest, archive
	} else if response.Manifest != nil || response.Archive != "" || response.ArchiveSHA256 != "" {
		return SubprocessInvocationResult{}, ErrSubprocessProtocol
	}
	return result, nil
}

func snapshotWithinProtocolLimit(snapshot SubprocessSnapshot) error {
	encoded, err := json.Marshal(snapshot)
	if err != nil || len(encoded) > maxSubprocessSnapshotBytes {
		return ErrSubprocessProtocol
	}
	return nil
}

func validateSubprocessResumeInput(expected SubprocessInvocationRequest, resume SubprocessResumeInput) error {
	if !workflowRunIDPattern.MatchString(resume.WorkflowRunID) || !ValidSubprocessApprovalID(resume.ApprovalID) ||
		(resume.GateStepID != "review-spec" && resume.GateStepID != "review-plan") || resume.ApprovalRevision < 1 ||
		(resume.Decision != "approve" && resume.Decision != "reject") || len(resume.Archive) == 0 || len(resume.Archive) > maxSubprocessCheckpointBytes ||
		!validSubprocessCheckpointManifest(resume.Manifest, expected, resume.Archive, resume.Manifest.ArchiveSHA256) ||
		resume.Manifest.AttemptID == expected.Command.AttemptID || checkpointGenerationNumber(resume.Manifest.Generation) >= expected.Command.Generation {
		return ErrSubprocessProtocol
	}
	return nil
}

func validSubprocessCheckpointManifest(manifest CheckpointManifest, expected SubprocessInvocationRequest, archive []byte, digest string) bool {
	if _, err := manifest.JSON(); err != nil || manifest.SchemaVersion != 2 || manifest.TenantID != expected.Command.TenantID ||
		manifest.RunID != expected.Command.WorkloadRunID || manifest.Subprocess.Type != "speckit" ||
		manifest.Subprocess.Version != "1" || manifest.CommitSHA != expected.CommitSHA || manifest.SourceSHA256 != expected.SourceSHA256 ||
		manifest.ArchiveBytes != int64(len(archive)) || len(archive) > maxSubprocessCheckpointBytes || len(manifest.Artifacts) != 0 {
		return false
	}
	actual := sha256Bytes(archive)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(digest)) == 1 && actual == manifest.ArchiveSHA256
}

func subprocessAttemptPins(input SubprocessInvocationRequest) runtimeAttemptPins {
	return runtimeAttemptPins{TenantID: input.Command.TenantID, RunID: input.Command.WorkloadRunID,
		AttemptID: input.Command.AttemptID, ResourcePlaneID: input.Command.ResourcePlaneID,
		Generation: input.Command.Generation, RepositoryID: input.RepositoryID,
		CommitSHA: input.CommitSHA, SourceSHA256: input.SourceSHA256}
}

func SubprocessInvocationPinsFromRequest(input SubprocessInvocationRequest) SubprocessInvocationPins {
	pins := subprocessAttemptPins(input)
	return SubprocessInvocationPins{TenantID: pins.TenantID, RunID: pins.RunID, AttemptID: pins.AttemptID,
		ResourcePlaneID: pins.ResourcePlaneID, Generation: pins.Generation, RepositoryID: pins.RepositoryID,
		CommitSHA: pins.CommitSHA, SourceSHA256: pins.SourceSHA256}
}

func validInvocationSource(archive []byte, expected string) bool {
	return len(archive) != 0 && len(archive) <= maxInvocationSourceBytes && sha256Bytes(archive) == expected
}

func sha256Bytes(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func checkpointGenerationNumber(name string) int64 {
	if !strings.HasPrefix(name, "generation-") {
		return int64(^uint64(0) >> 1)
	}
	value, err := strconv.ParseInt(strings.TrimPrefix(name, "generation-"), 10, 64)
	if err != nil || value < 1 {
		return int64(^uint64(0) >> 1)
	}
	return value
}
