package workloadagentcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
)

var checkpointDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var checkpointCommitDigest = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

const maxCheckpointArchiveBytes = 256 << 20
const maxCheckpointManifestBytes = 1 << 20
const maxCheckpointSubprocessConfigBytes = 64 << 10

type CheckpointRef struct {
	TenantID       string `json:"tenant_id"`
	RunID          string `json:"run_id"`
	AttemptID      string `json:"attempt_id"`
	Generation     string `json:"generation"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

func (ref CheckpointRef) JSON() ([]byte, error) {
	if !checkpointPathPart.MatchString(ref.TenantID) || !checkpointPathPart.MatchString(ref.RunID) ||
		!checkpointPathPart.MatchString(ref.AttemptID) || !checkpointPathPart.MatchString(ref.Generation) ||
		!checkpointDigest.MatchString(ref.ManifestSHA256) {
		return nil, errors.New("checkpoint reference is invalid")
	}
	return json.Marshal(ref)
}

func DecodeCheckpointRef(data []byte) (CheckpointRef, error) {
	var ref CheckpointRef
	if len(data) == 0 || len(data) > 4096 {
		return CheckpointRef{}, errors.New("checkpoint reference is invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&ref) != nil {
		return CheckpointRef{}, errors.New("checkpoint reference is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return CheckpointRef{}, errors.New("checkpoint reference is invalid")
	}
	if _, err := ref.JSON(); err != nil {
		return CheckpointRef{}, err
	}
	return ref, nil
}

type CheckpointManifest struct {
	SchemaVersion int               `json:"schema_version"`
	TenantID      string            `json:"tenant_id"`
	RunID         string            `json:"run_id"`
	AttemptID     string            `json:"attempt_id"`
	Generation    string            `json:"generation"`
	Subprocess    SubprocessSpec    `json:"subprocess"`
	CommitSHA     string            `json:"commit_sha"`
	SourceSHA256  string            `json:"source_sha256"`
	ArchiveSHA256 string            `json:"archive_sha256"`
	ArchiveBytes  int64             `json:"archive_bytes"`
	Artifacts     map[string]string `json:"artifacts,omitempty"`
}

type SaveCheckpointRequest struct {
	Manifest CheckpointManifest
	Archive  []byte
}

type CheckpointStore interface {
	Save(context.Context, SaveCheckpointRequest) (CheckpointRef, error)
	Restore(context.Context, CheckpointRef, string) error
	Delete(context.Context, CheckpointRef) error
}

// CheckpointManifestReader reads the immutable manifest associated with a
// checkpoint reference. Resume brokers use it to bind restored bytes to the
// original source, commit, and subprocess configuration without copying that
// execution state into DSQL.
type CheckpointManifestReader interface {
	ReadManifest(context.Context, CheckpointRef) (CheckpointManifest, error)
}

func (m CheckpointManifest) JSON() ([]byte, error) {
	if m.SchemaVersion != 2 || m.TenantID == "" || m.RunID == "" || m.AttemptID == "" || m.Generation == "" ||
		!checkpointCommitDigest.MatchString(m.CommitSHA) || !checkpointDigest.MatchString(m.SourceSHA256) || !checkpointDigest.MatchString(m.ArchiveSHA256) ||
		m.ArchiveBytes <= 0 || m.ArchiveBytes > maxCheckpointArchiveBytes {
		return nil, errors.New("checkpoint manifest is invalid")
	}
	if (m.Subprocess.Type != "direct" && m.Subprocess.Type != "speckit") ||
		(m.Subprocess.Version != "" && m.Subprocess.Version != "1") || len(m.Subprocess.Config) > maxCheckpointSubprocessConfigBytes {
		return nil, errors.New("checkpoint subprocess is invalid")
	}
	if len(m.Subprocess.Config) > 0 {
		var config map[string]json.RawMessage
		if json.Unmarshal(m.Subprocess.Config, &config) != nil || config == nil {
			return nil, errors.New("checkpoint subprocess config is invalid")
		}
	}
	data, err := json.Marshal(m)
	if err != nil || len(data) > maxCheckpointManifestBytes {
		return nil, errors.New("checkpoint manifest is invalid")
	}
	return data, nil
}

func (m CheckpointManifest) SHA256() (string, error) {
	payload, err := m.JSON()
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]), nil
}
