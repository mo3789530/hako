package workloadagentcore

import (
	"context"
	"encoding/json"
	"errors"
)

type ProcessState string

const (
	ProcessRunning   ProcessState = "running"
	ProcessWaiting   ProcessState = "waiting_approval"
	ProcessDone      ProcessState = "completed"
	ProcessFailed    ProcessState = "failed"
	ProcessCancelled ProcessState = "cancelled"
)

type ProcessRequest struct {
	RunID, TenantID, AttemptID string
	Task                       string
	Config                     json.RawMessage
}

type ResumeRequest struct {
	ProcessRequest
	CheckpointRef string
}

type ProcessResult struct {
	State         ProcessState     `json:"state"`
	CurrentStep   string           `json:"current_step,omitempty"`
	CheckpointRef string           `json:"checkpoint_ref,omitempty"`
	Artifacts     []ArtifactRef    `json:"artifacts,omitempty"`
	Approval      *ApprovalRequest `json:"approval,omitempty"`
	Error         string           `json:"error,omitempty"`
}

type ArtifactRef struct {
	Name      string `json:"name"`
	Reference string `json:"reference"`
	SHA256    string `json:"sha256"`
}

type ApprovalRequest struct {
	Revision int64  `json:"revision"`
	Summary  string `json:"summary"`
}

type Subprocess interface {
	Name() string
	Start(context.Context, ProcessRequest) (ProcessResult, error)
	Resume(context.Context, ResumeRequest) (ProcessResult, error)
}

var ErrSubprocessUnavailable = errors.New("coding agent subprocess is unavailable")

type SubprocessRegistry struct {
	items map[string]Subprocess
}

func NewSubprocessRegistry(items ...Subprocess) (*SubprocessRegistry, error) {
	registry := &SubprocessRegistry{items: make(map[string]Subprocess, len(items))}
	for _, item := range items {
		if item == nil || item.Name() == "" {
			return nil, ErrSubprocessUnavailable
		}
		if _, exists := registry.items[item.Name()]; exists {
			return nil, ErrSubprocessUnavailable
		}
		registry.items[item.Name()] = item
	}
	return registry, nil
}

func (r *SubprocessRegistry) Resolve(spec SubprocessSpec) (Subprocess, error) {
	if r == nil {
		return nil, ErrSubprocessUnavailable
	}
	if spec.Type == "" {
		spec.Type = "direct"
	}
	if spec.Version != "" && spec.Version != "1" {
		return nil, ErrSubprocessUnavailable
	}
	item, ok := r.items[spec.Type]
	if !ok {
		return nil, ErrSubprocessUnavailable
	}
	return item, nil
}

type DirectSubprocess struct{}

func (DirectSubprocess) Name() string { return "direct" }

func (DirectSubprocess) Start(ctx context.Context, request ProcessRequest) (ProcessResult, error) {
	if ctx == nil || ctx.Err() != nil || request.RunID == "" || request.TenantID == "" || request.AttemptID == "" || request.Task == "" {
		return ProcessResult{}, ErrSubprocessUnavailable
	}
	return ProcessResult{State: ProcessRunning}, nil
}

func (DirectSubprocess) Resume(ctx context.Context, request ResumeRequest) (ProcessResult, error) {
	if request.CheckpointRef != "" {
		return ProcessResult{}, ErrSubprocessUnavailable
	}
	return (DirectSubprocess{}).Start(ctx, request.ProcessRequest)
}
