package workloadcontroller

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagent"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadjobs"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

var ErrAgentCoreWorker = errors.New("AgentCore Workload worker could not safely complete the attempt")

type AgentCoreInvocationInput struct {
	Specification Specification
	Request       workloadagentcore.InvocationRequest
}

// AgentCoreInvocationResolver materializes request bytes from trusted,
// attempt-pinned Workload/source state. Queue payloads are not an authority.
type AgentCoreInvocationResolver interface {
	ResolveAgentCoreInvocation(context.Context, workloadjournal.Command) (AgentCoreInvocationInput, error)
}

type AgentCoreWorkloadWorkerConfig struct {
	Journal                workloadjournal.Store
	Inputs                 AgentCoreInvocationResolver
	Invoker                workloadagentcore.RuntimeInvoker
	Stopper                workloadagentcore.RuntimeSessionStopper
	Artifacts              workloadagent.AttemptChangeBundleWriter
	Publisher              ResultPublisher
	Subprocesses           *workloadagentcore.SubprocessRegistry
	SubprocessCheckpoints  workloadagentcore.CheckpointStore
	SubprocessSnapshots    workloadagentcore.SubprocessSnapshotStore
	SubprocessHandoffs     SubprocessHandoffResultPublisher
	SubprocessResumeBroker SubprocessResumeBroker
	LeaseTTL               time.Duration
	// LeaseHeartbeatInterval defaults to one third of LeaseTTL. Tests may set
	// a shorter interval to exercise failure fencing without waiting minutes.
	LeaseHeartbeatInterval time.Duration
	Now                    func() time.Time
}

// AgentCoreWorkloadWorker composes one synchronous Runtime invocation with the
// existing Workload result and cleanup fence. It is provider-agnostic and
// makes no AWS calls during construction; the deployment must still keep this
// worker default-off until the IAM/isolation gates pass.
type AgentCoreWorkloadWorker struct {
	config AgentCoreWorkloadWorkerConfig
}

func NewAgentCoreWorkloadWorker(config AgentCoreWorkloadWorkerConfig) (*AgentCoreWorkloadWorker, error) {
	if config.Journal == nil || config.Inputs == nil || config.Invoker == nil || config.Stopper == nil || config.Publisher == nil {
		return nil, ErrAgentCoreWorker
	}
	handoffDependencies := 0
	if config.SubprocessCheckpoints != nil {
		handoffDependencies++
	}
	if config.SubprocessSnapshots != nil {
		handoffDependencies++
	}
	if config.SubprocessHandoffs != nil {
		handoffDependencies++
	}
	if handoffDependencies != 0 && handoffDependencies != 3 {
		return nil, ErrAgentCoreWorker
	}
	if config.SubprocessCheckpoints != nil {
		if _, ok := config.SubprocessCheckpoints.(workloadagentcore.CheckpointManifestReader); !ok {
			return nil, ErrAgentCoreWorker
		}
	}
	if config.LeaseTTL == 0 {
		config.LeaseTTL = 20 * time.Minute
	}
	if config.Subprocesses == nil {
		registry, err := workloadagentcore.NewSubprocessRegistry(workloadagentcore.DirectSubprocess{})
		if err != nil {
			return nil, ErrAgentCoreWorker
		}
		config.Subprocesses = registry
	}
	// The invocation API permits up to 15 minutes. Keep a bounded safety margin
	// in the lease for response handling, result checkpoint, stop and publish.
	if config.LeaseTTL < 20*time.Minute || config.LeaseTTL > 30*time.Minute {
		return nil, ErrAgentCoreWorker
	}
	if config.LeaseHeartbeatInterval == 0 {
		config.LeaseHeartbeatInterval = config.LeaseTTL / 3
	}
	if config.LeaseHeartbeatInterval < 10*time.Millisecond || config.LeaseHeartbeatInterval >= config.LeaseTTL/2 {
		return nil, ErrAgentCoreWorker
	}
	if config.Now == nil {
		config.Now = func() time.Time { return time.Now().UTC() }
	}
	return &AgentCoreWorkloadWorker{config: config}, nil
}

// Run processes or recovers one attempt. Once a journal is Running it never
// invokes again; it records a bounded failure and proceeds to stop/cleanup.
// The same journal CAS lease fences invocation, stop, result checkpoint and
// publication. A caller must use this entrypoint for cancellation work too.
func (w *AgentCoreWorkloadWorker) Run(ctx context.Context, command workloadjournal.Command) (snapshot workloadjournal.Snapshot, err error) {
	if w == nil || ctx == nil || ctx.Err() != nil || !validAgentCoreCommand(command) {
		return workloadjournal.Snapshot{}, ErrAgentCoreWorker
	}
	current, err := w.config.Journal.Get(ctx, command.TenantID, command.WorkloadRunID, command.AttemptID)
	if err != nil || current.ETag == "" || current.Journal.Validate() != nil || !matchesAgentCoreCommand(current.Journal, command) {
		return workloadjournal.Snapshot{}, ErrAgentCoreWorker
	}
	if current.Journal.ResultPublished || current.Journal.HandoffPublished {
		return current, nil
	}
	owner, err := newAgentCoreLeaseOwner()
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	lease, current, err := workloadjournal.AcquireAttemptLease(ctx, w.config.Journal, command, owner, w.config.Now(), w.config.LeaseTTL)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	leaseState := &agentCoreLeaseState{lease: lease}
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if releaseErr := workloadjournal.ReleaseAttemptLease(releaseCtx, w.config.Journal, leaseState.current(), w.config.Now()); err == nil && releaseErr != nil {
			err = ErrAgentCoreWorker
		}
	}()
	workCtx, cancelWork := context.WithCancel(ctx)
	heartbeatErr, heartbeatDone := w.startLeaseHeartbeat(workCtx, cancelWork, leaseState)
	current, runErr := w.runLeased(workCtx, command, leaseState, current)
	cancelWork()
	<-heartbeatDone
	select {
	case <-heartbeatErr:
		return current, ErrAgentCoreWorker
	default:
	}
	return current, runErr
}

func (w *AgentCoreWorkloadWorker) startLeaseHeartbeat(ctx context.Context, cancel context.CancelFunc,
	leaseState *agentCoreLeaseState) (<-chan struct{}, <-chan struct{}) {
	failed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(w.config.LeaseHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewCtx, renewCancel := context.WithTimeout(ctx, 5*time.Second)
				_, err := leaseState.renew(renewCtx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
				renewCancel()
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					close(failed)
					cancel()
					return
				}
			}
		}
	}()
	return failed, done
}

func (w *AgentCoreWorkloadWorker) runLeased(ctx context.Context, command workloadjournal.Command,
	leaseState *agentCoreLeaseState, current workloadjournal.Snapshot) (workloadjournal.Snapshot, error) {
	spec, err := decodeAgentCoreWorkloadSpecification(current.Journal)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	if current.Journal.ExecutionState == workloadjournal.Launching {
		var result workloadjobs.WorkloadResult
		if spec.Subprocess.Type == "speckit" && w.subprocessHandoffEnabled() {
			current, result, err = w.runSpecKitAttempt(ctx, command, leaseState, current, spec)
			if err != nil {
				return current, err
			}
			if current.Journal.ExecutionState != workloadjournal.HandoffPending && current.Journal.ExecutionState != workloadjournal.WaitingApproval {
				current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
				if err != nil {
					return current, ErrAgentCoreWorker
				}
				current, err = w.checkpointTerminalResult(ctx, current, spec, result)
				if err != nil {
					return current, ErrAgentCoreWorker
				}
			}
		} else {
			process, processErr := w.config.Subprocesses.Resolve(spec.Subprocess)
			switch {
			case current.Journal.CancelRequested:
				result = agentCoreFailureResult(spec, domain.WorkloadCancelled, "cancelled", w.config.Now())
			case processErr != nil:
				result = agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_unsupported", w.config.Now())
			case !w.config.Now().Before(spec.Deadline):
				result = agentCoreFailureResult(spec, domain.WorkloadTimedOut, "job_timeout", w.config.Now())
			default:
				resolved, resolveErr := w.config.Inputs.ResolveAgentCoreInvocation(ctx, command)
				resolvedHash, specErr := specificationHash(resolved.Specification, command)
				if resolveErr != nil || specErr != nil || resolvedHash != current.Journal.SpecificationHash || resolved.Request.Command != command {
					return current, ErrAgentCoreWorker
				}
				if !sameSubprocessSpec(spec.Subprocess, resolved.Request.Subprocess) || workloadagentcore.ValidateInvocationRequest(resolved.Request) != nil {
					// Do not start an adapter until the Runtime protocol can represent
					// the same frozen subprocess. Adapter startup may have side effects.
					result = agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_unsupported", w.config.Now())
				} else {
					processResult, startErr := process.Start(ctx, workloadagentcore.ProcessRequest{RunID: command.WorkloadRunID,
						TenantID: command.TenantID, AttemptID: command.AttemptID, Task: resolved.Request.Task,
						Config: spec.Subprocess.Config})
					if startErr != nil {
						result = agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_start_failed", w.config.Now())
					} else if failureCode := subprocessStartFailureCode(processResult); failureCode != "" {
						result = agentCoreFailureResult(spec, domain.WorkloadFailed, failureCode, w.config.Now())
					} else {
						current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
						if err != nil {
							return current, ErrAgentCoreWorker
						}
						claimed, draft, invokeErr := workloadagentcore.InvokeOnce(ctx, w.config.Journal, current, leaseState.current(),
							resolved.Request, w.config.Invoker, w.config.Now())
						if invokeErr != nil {
							if claimed.ETag == "" || claimed.Journal.ExecutionState != workloadjournal.Running {
								return current, ErrAgentCoreWorker
							}
							result = agentCoreFailureResult(spec, domain.WorkloadFailed, "agentcore_invocation_unknown", w.config.Now())
							if !w.config.Now().Before(spec.Deadline) {
								result = agentCoreFailureResult(spec, domain.WorkloadTimedOut, "job_timeout", w.config.Now())
							}
							current = claimed
						} else {
							result, err = AgentCoreWorkloadResult(ctx, spec, resolved.Request, draft, w.config.Artifacts, w.config.Now())
							if err != nil {
								result = agentCoreFailureResult(spec, domain.WorkloadFailed, "agentcore_artifact_failed", w.config.Now())
							}
							if !w.config.Now().Before(spec.Deadline) {
								result = agentCoreFailureResult(spec, domain.WorkloadTimedOut, "job_timeout", w.config.Now())
							}
							current = claimed
						}
					}
				}
			}
			current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
			if err != nil {
				return current, ErrAgentCoreWorker
			}
			current, err = w.checkpointTerminalResult(ctx, current, spec, result)
			if err != nil {
				return current, ErrAgentCoreWorker
			}
		}
		if current.Journal.ExecutionState == workloadjournal.HandoffPending {
			current, err = w.publishPendingSubprocessHandoff(ctx, command, leaseState, current)
			if err != nil {
				return current, err
			}
		}
	} else if current.Journal.ExecutionState == workloadjournal.HandoffPending {
		current, err = w.publishPendingSubprocessHandoff(ctx, command, leaseState, current)
		if err != nil {
			return current, err
		}
	} else if current.Journal.ExecutionState == workloadjournal.Running {
		// A previous worker claimed InvokeAgentRuntime but did not durably
		// checkpoint a response. The result cannot be reconstructed safely.
		result := agentCoreFailureResult(spec, domain.WorkloadFailed, "agentcore_invocation_unknown", w.config.Now())
		if !w.config.Now().Before(spec.Deadline) {
			result = agentCoreFailureResult(spec, domain.WorkloadTimedOut, "job_timeout", w.config.Now())
		}
		current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
		if err != nil {
			return current, ErrAgentCoreWorker
		}
		current, err = w.checkpointTerminalResult(ctx, current, spec, result)
		if err != nil {
			return current, ErrAgentCoreWorker
		}
	} else if !agentCoreTerminal(current.Journal.ExecutionState) {
		return current, ErrAgentCoreWorker
	}

	var result workloadjobs.WorkloadResult
	pausedHandoff := current.Journal.ExecutionState == workloadjournal.WaitingApproval
	if !pausedHandoff {
		result, err = decodeAgentCoreWorkloadResult(current.Journal, spec)
		if err != nil {
			return current, ErrAgentCoreWorker
		}
	}
	current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	current, err = workloadagentcore.StopAndConfirmCleanup(ctx, w.config.Journal, current, leaseState.current(), w.config.Stopper, w.config.Now())
	if err != nil || current.Journal.CleanupState != workloadjournal.CleanupConfirmed {
		return current, ErrAgentCoreWorker
	}
	current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	if pausedHandoff {
		next := current.Journal
		next.HandoffPublished = true
		next.Revision++
		next.UpdatedAt = w.config.Now().UTC()
		if workloadjournal.ValidateUpdate(current, next) != nil {
			return current, ErrAgentCoreWorker
		}
		published, err := w.config.Journal.CompareAndSwap(ctx, current, next)
		if err != nil {
			return current, ErrAgentCoreWorker
		}
		return published, nil
	}
	if err := w.config.Publisher.Publish(ctx, result); err != nil {
		return current, ErrAgentCoreWorker
	}
	next := current.Journal
	next.ResultPublished = true
	next.Revision++
	next.UpdatedAt = w.config.Now().UTC()
	if workloadjournal.ValidateUpdate(current, next) != nil {
		return current, ErrAgentCoreWorker
	}
	published, err := w.config.Journal.CompareAndSwap(ctx, current, next)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	return published, nil
}

func sameSubprocessSpec(left, right workloadagentcore.SubprocessSpec) bool {
	if left.Type == "" {
		left.Type = "direct"
	}
	if right.Type == "" {
		right.Type = "direct"
	}
	if left.Version == "" {
		left.Version = "1"
	}
	if right.Version == "" {
		right.Version = "1"
	}
	return left.Type == right.Type && left.Version == right.Version && bytes.Equal(left.Config, right.Config)
}

func (w *AgentCoreWorkloadWorker) subprocessHandoffEnabled() bool {
	return w != nil && w.config.SubprocessCheckpoints != nil && w.config.SubprocessSnapshots != nil && w.config.SubprocessHandoffs != nil
}

func (w *AgentCoreWorkloadWorker) runSpecKitAttempt(ctx context.Context, command workloadjournal.Command,
	leaseState *agentCoreLeaseState, current workloadjournal.Snapshot, spec Specification) (workloadjournal.Snapshot, workloadjobs.WorkloadResult, error) {
	if current.Journal.CancelRequested {
		return current, agentCoreFailureResult(spec, domain.WorkloadCancelled, "cancelled", w.config.Now()), nil
	}
	if !w.config.Now().Before(spec.Deadline) {
		return current, agentCoreFailureResult(spec, domain.WorkloadTimedOut, "job_timeout", w.config.Now()), nil
	}
	resolved, resolveErr := w.config.Inputs.ResolveAgentCoreInvocation(ctx, command)
	resolvedHash, specErr := specificationHash(resolved.Specification, command)
	if resolveErr != nil || specErr != nil || resolvedHash != current.Journal.SpecificationHash || resolved.Request.Command != command ||
		!sameSubprocessSpec(spec.Subprocess, resolved.Request.Subprocess) || len(resolved.Request.SourceArchive) == 0 ||
		!digestPattern.MatchString(resolved.Request.SourceSHA256) || !commitPattern.MatchString(resolved.Request.CommitSHA) {
		return current, agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_unsupported", w.config.Now()), nil
	}
	request := workloadagentcore.SubprocessInvocationRequest{Mode: workloadagentcore.SubprocessInvocationStart,
		Command: command, Subprocess: spec.Subprocess, RepositoryID: resolved.Request.RepositoryID,
		CommitSHA: resolved.Request.CommitSHA, SourceSHA256: resolved.Request.SourceSHA256,
		Task: resolved.Request.Task, SourceArchive: append([]byte(nil), resolved.Request.SourceArchive...)}
	if command.Generation > 1 {
		if w.config.SubprocessResumeBroker == nil {
			return current, agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_resume_unavailable", w.config.Now()), nil
		}
		request, resolveErr = ResolveSubprocessResumeRequest(ctx, w.config.SubprocessResumeBroker, request)
		if resolveErr != nil {
			return current, agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_resume_unavailable", w.config.Now()), nil
		}
	}
	if _, err := workloadagentcore.EncodeSubprocessInvocationRequest(request); err != nil {
		return current, agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_unsupported", w.config.Now()), nil
	}
	current, err := leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
	if err != nil {
		return current, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
	}
	claimed, response, invokeErr := workloadagentcore.InvokeSubprocessOnce(ctx, w.config.Journal, current, leaseState.current(),
		request, w.config.Invoker, w.config.Now())
	if invokeErr != nil {
		if claimed.ETag == "" || claimed.Journal.ExecutionState != workloadjournal.Running {
			return current, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
		}
		failure := agentCoreFailureResult(spec, domain.WorkloadFailed, "agentcore_invocation_unknown", w.config.Now())
		if !w.config.Now().Before(spec.Deadline) {
			failure = agentCoreFailureResult(spec, domain.WorkloadTimedOut, "job_timeout", w.config.Now())
		}
		return claimed, failure, nil
	}
	if response.Snapshot.State == workloadagentcore.ProcessWaiting {
		handoff, err := PersistPausedSubprocessResult(ctx, w.config.SubprocessCheckpoints, w.config.SubprocessSnapshots, request, response)
		if err != nil {
			return claimed, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
		}
		reference := SubprocessHandoffReference{Attempt: handoff.Attempt, Checkpoint: handoff.Checkpoint, SnapshotRef: handoff.SnapshotRef}
		referenceJSON, err := reference.JSON()
		if err != nil {
			return claimed, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
		}
		claimed, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
		if err != nil || claimed.Journal.ExecutionState != workloadjournal.Running {
			return claimed, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
		}
		next := claimed.Journal
		next.ExecutionState = workloadjournal.HandoffPending
		next.SubprocessHandoffRef = referenceJSON
		next.Revision++
		next.UpdatedAt = w.config.Now().UTC()
		if workloadjournal.ValidateUpdate(claimed, next) != nil {
			return claimed, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
		}
		pending, err := w.config.Journal.CompareAndSwap(ctx, claimed, next)
		if err != nil {
			return claimed, workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
		}
		return pending, workloadjobs.WorkloadResult{}, nil
	}
	if response.Snapshot.State == workloadagentcore.ProcessDone {
		return claimed, workloadjobs.WorkloadResult{SchemaVersion: 1, TenantID: domain.TenantID(spec.Identity.TenantID),
			WorkloadRunID: domain.WorkloadRunID(spec.Identity.WorkloadRunID), AttemptID: spec.Identity.AttemptID,
			Generation: spec.Identity.Generation, ResourcePlaneID: domain.ResourcePlaneID(spec.Identity.ResourcePlaneID),
			CorrelationID: spec.CorrelationID, CommitSHA: spec.CommitSHA, Status: domain.WorkloadSucceeded,
			CompletedAt: w.config.Now().UTC()}, nil
	}
	return claimed, agentCoreFailureResult(spec, domain.WorkloadFailed, "subprocess_failed", w.config.Now()), nil
}

func (w *AgentCoreWorkloadWorker) publishPendingSubprocessHandoff(ctx context.Context, command workloadjournal.Command,
	leaseState *agentCoreLeaseState, current workloadjournal.Snapshot) (workloadjournal.Snapshot, error) {
	if !w.subprocessHandoffEnabled() || current.Journal.ExecutionState != workloadjournal.HandoffPending {
		return current, ErrAgentCoreWorker
	}
	reference, err := DecodeSubprocessHandoffReference(current.Journal.SubprocessHandoffRef)
	if err != nil || reference.Attempt.TenantID != command.TenantID || reference.Attempt.RunID != command.WorkloadRunID ||
		reference.Attempt.AttemptID != command.AttemptID || reference.Attempt.Generation != command.Generation ||
		reference.Attempt.ResourcePlaneID != command.ResourcePlaneID {
		return current, ErrAgentCoreWorker
	}
	handoff, err := LoadSubprocessHandoff(ctx, reference, w.config.SubprocessCheckpoints, w.config.SubprocessSnapshots)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	if err := w.config.SubprocessHandoffs.Publish(ctx, command, handoff); err != nil {
		return current, ErrAgentCoreWorker
	}
	current, err = leaseState.renew(ctx, w.config.Journal, w.config.Now(), w.config.LeaseTTL)
	if err != nil {
		return current, ErrAgentCoreWorker
	}
	next := current.Journal
	next.ExecutionState = workloadjournal.WaitingApproval
	next.CleanupState = workloadjournal.CleanupPending
	next.Revision++
	next.UpdatedAt = w.config.Now().UTC()
	if workloadjournal.ValidateUpdate(current, next) != nil {
		return current, ErrAgentCoreWorker
	}
	return w.config.Journal.CompareAndSwap(ctx, current, next)
}

func subprocessStartFailureCode(result workloadagentcore.ProcessResult) string {
	switch result.State {
	case workloadagentcore.ProcessRunning:
		return ""
	case workloadagentcore.ProcessFailed:
		return "subprocess_failed"
	case workloadagentcore.ProcessWaiting:
		return "subprocess_waiting_unsupported"
	case workloadagentcore.ProcessDone:
		return "subprocess_completed_without_result"
	default:
		return "subprocess_invalid_state"
	}
}

type agentCoreLeaseState struct {
	mu    sync.Mutex
	lease workloadjournal.AttemptLease
}

func (s *agentCoreLeaseState) current() workloadjournal.AttemptLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lease
}

func (s *agentCoreLeaseState) renew(ctx context.Context, store workloadjournal.Store, now time.Time,
	ttl time.Duration) (workloadjournal.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for attempt := 0; attempt < 3; attempt++ {
		lease, snapshot, err := workloadjournal.RenewAttemptLease(ctx, store, s.lease, now, ttl)
		if err == nil {
			s.lease = lease
			return snapshot, nil
		}
		if !errors.Is(err, workloadjournal.ErrConflict) || attempt == 2 {
			return workloadjournal.Snapshot{}, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return workloadjournal.Snapshot{}, ctx.Err()
		case <-timer.C:
		}
	}
	return workloadjournal.Snapshot{}, ErrAgentCoreWorker
}

func (w *AgentCoreWorkloadWorker) checkpointTerminalResult(ctx context.Context, current workloadjournal.Snapshot,
	spec Specification, result workloadjobs.WorkloadResult) (workloadjournal.Snapshot, error) {
	if workloadjobs.ValidateResult(result) != nil || validateResult(result, spec) != nil || result.TenantID != domain.TenantID(current.Journal.TenantID) ||
		result.WorkloadRunID != domain.WorkloadRunID(current.Journal.WorkloadRunID) || result.AttemptID != current.Journal.AttemptID ||
		result.Generation != current.Journal.Generation || result.ResourcePlaneID != domain.ResourcePlaneID(current.Journal.ResourcePlaneID) {
		return current, ErrAgentCoreWorker
	}
	payload, err := json.Marshal(result)
	if err != nil || len(payload) > 32<<10 {
		return current, ErrAgentCoreWorker
	}
	next := current.Journal
	next.ExecutionState = workloadjournal.ExecutionState(result.Status)
	next.CleanupState = workloadjournal.CleanupPending
	next.ResultPayload = payload
	next.Revision++
	next.UpdatedAt = w.config.Now().UTC()
	if workloadjournal.ValidateUpdate(current, next) != nil {
		return current, ErrAgentCoreWorker
	}
	return w.config.Journal.CompareAndSwap(ctx, current, next)
}

func decodeAgentCoreWorkloadSpecification(j workloadjournal.Journal) (Specification, error) {
	if j.Validate() != nil || len(j.SpecificationPayload) == 0 || j.SpecificationHash == "" {
		return Specification{}, ErrSpecification
	}
	decoder := json.NewDecoder(bytes.NewReader(j.SpecificationPayload))
	decoder.DisallowUnknownFields()
	var spec Specification
	if decoder.Decode(&spec) != nil || decoder.Decode(new(any)) != io.EOF {
		return Specification{}, ErrSpecification
	}
	hash, err := specificationHash(spec, identity(j))
	if err != nil || hash != j.SpecificationHash || spec.Kind != domain.WorkloadAgent {
		return Specification{}, ErrSpecification
	}
	if spec.Subprocess.Type == "" {
		spec.Subprocess.Type = "direct"
	}
	if (spec.Subprocess.Type != "direct" && spec.Subprocess.Type != "speckit") ||
		(spec.Subprocess.Version != "" && spec.Subprocess.Version != "1") || len(spec.Subprocess.Config) != 0 {
		return Specification{}, ErrSpecification
	}
	return spec, nil
}

func decodeAgentCoreWorkloadResult(j workloadjournal.Journal, spec Specification) (workloadjobs.WorkloadResult, error) {
	if len(j.ResultPayload) == 0 {
		return workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
	}
	var result workloadjobs.WorkloadResult
	if json.Unmarshal(j.ResultPayload, &result) != nil || validateResult(result, spec) != nil ||
		workloadjournal.ExecutionState(result.Status) != j.ExecutionState {
		return workloadjobs.WorkloadResult{}, ErrAgentCoreWorker
	}
	return result, nil
}

func agentCoreFailureResult(spec Specification, status domain.WorkloadRunState, code string, completedAt time.Time) workloadjobs.WorkloadResult {
	return workloadjobs.WorkloadResult{SchemaVersion: 1, TenantID: domain.TenantID(spec.Identity.TenantID),
		WorkloadRunID: domain.WorkloadRunID(spec.Identity.WorkloadRunID), AttemptID: spec.Identity.AttemptID,
		Generation: spec.Identity.Generation, ResourcePlaneID: domain.ResourcePlaneID(spec.Identity.ResourcePlaneID),
		CorrelationID: spec.CorrelationID, CommitSHA: spec.CommitSHA, Status: status, ExitCode: 1,
		ErrorCode: code, CompletedAt: completedAt.UTC()}
}

func agentCoreTerminal(state workloadjournal.ExecutionState) bool {
	switch state {
	case workloadjournal.WaitingApproval, workloadjournal.Succeeded, workloadjournal.Failed, workloadjournal.Cancelled, workloadjournal.TimedOut:
		return true
	default:
		return false
	}
}

func validAgentCoreCommand(command workloadjournal.Command) bool {
	_, err := workloadagentcore.SessionID(command)
	return err == nil
}

func matchesAgentCoreCommand(j workloadjournal.Journal, command workloadjournal.Command) bool {
	return identity(j) == command
}

func newAgentCoreLeaseOwner() (string, error) {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	return "agentcore-" + hex.EncodeToString(entropy[:]), nil
}
