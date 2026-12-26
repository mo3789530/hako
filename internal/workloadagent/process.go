package workloadagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/factoryconfig"
	"github.com/mo3789530/hako/internal/githubapp"
	"github.com/mo3789530/hako/internal/runtime/fake"
	"github.com/mo3789530/hako/internal/servicecatalog"
	"github.com/mo3789530/hako/internal/workloadjobs"
	"github.com/mo3789530/hako/internal/workloadjournal"
	"github.com/mo3789530/hako/internal/workloadsource"
)

const (
	defaultAgentOutputLimit = 1 << 20
	maxLintDiagnosticOutput = 128 << 10
	maxLintDiagnosticBytes  = 1000
	maxLintAnnotationJSON   = 48 << 10
)

var (
	ErrExecutionPlan                = errors.New("trusted Workload execution plan is invalid")
	ErrFactoryManifest              = errors.New("Hako factory manifest is invalid for this Run")
	ErrAgentExecutorUnavailable     = errors.New("native Agent executor is not configured")
	ErrProcessExit                  = errors.New("Workload process exited unsuccessfully")
	ErrJobResourceLimitsUnavailable = errors.New("Job process resource limits are unavailable")
	ErrVerifierProfileUnavailable   = errors.New("required verifier profile is unavailable")
	lintDiagnosticPattern           = regexp.MustCompile(`^(.+\.go):([0-9]+)(?::([0-9]+))?:\s*(\S.*)$`)
)

type ExecutionPlan struct {
	Identity               workloadjournal.Command
	Kind                   domain.WorkloadKind
	RepositoryPath         string
	SourceDigest           string
	CommitSHA              string
	TriggerEvent           string
	TriggerBranch          string
	CorrelationID          string
	JobMemoryLimitMB       int
	JobCPULimitMillis      int
	AgentIntegrationID     string
	AgentInstallationID    int64
	AgentRepositoryID      int64
	AgentTaskContextSHA256 string
	AgentTask              *AgentTask
	AgentModelCredential   []byte
	FactoryPipelines       []factoryconfig.ExecutionPlan
	Deadline               time.Time
}

func (ExecutionPlan) String() string   { return "[REDACTED Workload execution plan]" }
func (ExecutionPlan) GoString() string { return "[REDACTED Workload execution plan]" }

// ExecutionResolver must resolve a repository path from the trusted attempt
// record. No path or command is accepted from the repository or HTTP request.
type ExecutionResolver interface {
	ResolveExecution(context.Context, TicketClaims) (ExecutionPlan, error)
}

type ManagedProcess interface {
	Wait() (int, error)
}

type ProcessFactory interface {
	Start(context.Context, ExecutionPlan, io.Writer) (ManagedProcess, error)
}

// NativeAgentCredentialProcessFactory is an explicit capability: a factory
// must consume the attempt-scoped model credential during Start and must not
// retain the provided byte slice after returning.
type NativeAgentCredentialProcessFactory interface {
	ProcessFactory
	SupportsNativeAgentCredential() bool
}

type AttemptLogWriter interface {
	PutAttemptLogs(context.Context, workloadjournal.Command, []byte, string) (workloadjobs.WorkloadLogArtifact, error)
}

// JobProcessResourceScope places child commands in an attempt-scoped kernel
// resource group. Production Linux execution requires this for untrusted
// repository commands with a non-root command identity.
type JobProcessResourceScope interface {
	FileDescriptor() int
	Close(context.Context) error
}

type JobProcessResourceLimiter interface {
	Open(context.Context, int, int) (JobProcessResourceScope, error)
}

type ProcessConfig struct {
	Resolver  ExecutionResolver
	Factory   ProcessFactory
	MaxOutput int
	Now       func() time.Time
}

type ProcessBackend struct {
	mu        sync.Mutex
	config    ProcessConfig
	root      context.Context
	cancel    context.CancelFunc
	attempt   *processAttempt
	waitGroup sync.WaitGroup
	closed    bool
}

type processAttempt struct {
	claims          TicketClaims
	plan            ExecutionPlan
	state           workloadjournal.ExecutionState
	result          workloadjobs.WorkloadResult
	logs            []byte
	changeBundle    []byte
	modelCredential []byte
	output          *boundedOutput
	cancel          context.CancelFunc
}

func NewProcessBackend(config ProcessConfig) (*ProcessBackend, error) {
	if config.Resolver == nil {
		return nil, ErrExecutionPlan
	}
	if config.Factory == nil {
		config.Factory = GoTestProcessFactory{}
	}
	if config.MaxOutput == 0 {
		config.MaxOutput = defaultAgentOutputLimit
	}
	if config.MaxOutput < 1 || config.MaxOutput > 16<<20 {
		return nil, ErrExecutionPlan
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	root, cancel := context.WithCancel(context.Background())
	return &ProcessBackend{config: config, root: root, cancel: cancel}, nil
}

func (b *ProcessBackend) Start(ctx context.Context, claims TicketClaims, req StartRequest) error {
	if b != nil {
		defer clear(req.AgentModelCredential)
	}
	if b == nil || ctx == nil || claims.Operation != OperationStart || claims.Execution == nil || claims.Identity.Command() != req.Identity.Command() || validateStart(req) != nil ||
		claims.Execution.SourceDigest != req.SourceDigest || claims.Execution.CommitSHA != req.CommitSHA || !claims.Execution.Deadline.Equal(req.Deadline) {
		return ErrProtocolRequest
	}
	if req.Kind == domain.WorkloadAgent && ((claims.Execution.TriggerEvent != "issue_comment" && claims.Execution.TriggerEvent != "web") || claims.Execution.TriggerEvent != agentTaskTriggerEvent(*req.AgentTask) || claims.Execution.TriggerBranch != req.AgentTask.DefaultBranch ||
		claims.Execution.AgentIntegrationID != req.AgentTask.IntegrationID || claims.Execution.AgentInstallationID != req.AgentTask.InstallationID ||
		claims.Execution.AgentRepositoryID != req.AgentTask.RepositoryID || claims.Execution.AgentTaskContextSHA256 != req.AgentTask.ContextSHA256) {
		return ErrProtocolRequest
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.root.Err() != nil {
		return ErrAgentBusy
	}
	if b.attempt != nil {
		if b.attempt.claims.MicroVMID != claims.MicroVMID || b.attempt.claims.Identity.Command() != claims.Identity.Command() ||
			b.attempt.plan.SourceDigest != req.SourceDigest || b.attempt.plan.CommitSHA != req.CommitSHA || !b.attempt.plan.Deadline.Equal(req.Deadline) ||
			b.attempt.plan.Kind != req.Kind || claims.Execution.Kind != req.Kind ||
			!sameAgentTask(b.attempt.plan.AgentTask, req.AgentTask) ||
			b.attempt.plan.TriggerEvent != claims.Execution.TriggerEvent || b.attempt.plan.TriggerBranch != claims.Execution.TriggerBranch ||
			b.attempt.plan.CorrelationID != claims.Execution.CorrelationID ||
			b.attempt.plan.JobMemoryLimitMB != claims.Execution.JobMemoryLimitMB ||
			b.attempt.plan.JobCPULimitMillis != claims.Execution.JobCPULimitMillis {
			return ErrAttemptConflict
		}
		return nil
	}
	plan, err := b.config.Resolver.ResolveExecution(ctx, claims)
	if err != nil {
		if errors.Is(err, ErrFactoryManifest) {
			b.recordFactoryManifestFailure(claims, req)
			return nil
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deadlineIn := plan.Deadline.Sub(b.config.Now())
	if plan.Identity != claims.Identity.Command() || plan.Kind != req.Kind || plan.SourceDigest != req.SourceDigest || plan.CommitSHA != req.CommitSHA ||
		plan.AgentIntegrationID != claims.Execution.AgentIntegrationID || plan.AgentInstallationID != claims.Execution.AgentInstallationID ||
		plan.AgentRepositoryID != claims.Execution.AgentRepositoryID ||
		plan.AgentTaskContextSHA256 != claims.Execution.AgentTaskContextSHA256 ||
		plan.TriggerEvent != claims.Execution.TriggerEvent || plan.TriggerBranch != claims.Execution.TriggerBranch ||
		plan.CorrelationID != claims.Execution.CorrelationID || plan.JobMemoryLimitMB != claims.Execution.JobMemoryLimitMB ||
		plan.JobCPULimitMillis != claims.Execution.JobCPULimitMillis ||
		!plan.Deadline.Equal(req.Deadline) || deadlineIn <= 0 || deadlineIn > 8*time.Hour {
		return ErrExecutionPlan
	}
	if req.AgentTask != nil {
		task := *req.AgentTask
		plan.AgentTask = &task
	}
	if len(req.AgentModelCredential) != 0 {
		credentialFactory, ok := b.config.Factory.(NativeAgentCredentialProcessFactory)
		if req.Kind != domain.WorkloadAgent || !ok || !credentialFactory.SupportsNativeAgentCredential() {
			b.recordAgentExecutorUnavailable(claims, req)
			return nil
		}
		plan.AgentModelCredential = req.AgentModelCredential
	}
	modelCredentialForRedaction := append([]byte(nil), req.AgentModelCredential...)
	processCtx, cancel := context.WithTimeout(b.root, deadlineIn)
	output := &boundedOutput{limit: b.config.MaxOutput}
	process, err := b.config.Factory.Start(processCtx, plan, output)
	clear(plan.AgentModelCredential)
	if err != nil {
		clear(modelCredentialForRedaction)
		cancel()
		if errors.Is(err, ErrAgentExecutorUnavailable) {
			b.recordAgentExecutorUnavailable(claims, req)
			return nil
		}
		return ErrAgentBusy
	}
	attempt := &processAttempt{claims: claims, plan: plan, state: workloadjournal.Running,
		output: output, cancel: cancel, modelCredential: modelCredentialForRedaction}
	b.attempt = attempt
	b.waitGroup.Add(1)
	go b.wait(attempt, processCtx, process)
	return nil
}

func agentTaskTriggerEvent(task AgentTask) string {
	if task.SourceType == "web" {
		return "web"
	}
	if task.SourceType == "github_actions" {
		return "github_actions"
	}
	return "issue_comment"
}

func sameAgentTask(left, right *AgentTask) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func (b *ProcessBackend) recordAgentExecutorUnavailable(claims TicketClaims, req StartRequest) {
	completed := b.config.Now().UTC()
	const message = "[Hako] native Agent executor is not configured for this runtime\n"
	output := &boundedOutput{limit: b.config.MaxOutput}
	_, _ = output.Write([]byte(message))
	identity := claims.Identity.Command()
	result := workloadjobs.WorkloadResult{SchemaVersion: 1, TenantID: domain.TenantID(identity.TenantID),
		WorkloadRunID: domain.WorkloadRunID(identity.WorkloadRunID), AttemptID: identity.AttemptID, Generation: identity.Generation,
		ResourcePlaneID: domain.ResourcePlaneID(identity.ResourcePlaneID), CommitSHA: req.CommitSHA,
		CorrelationID: claims.Execution.CorrelationID, Status: domain.WorkloadFailed, ExitCode: 1,
		ErrorCode: "agent_executor_unavailable", CompletedAt: completed}
	var task *AgentTask
	if req.AgentTask != nil {
		copy := *req.AgentTask
		task = &copy
	}
	b.attempt = &processAttempt{claims: claims, plan: ExecutionPlan{Identity: identity, Kind: req.Kind, AgentTask: task,
		AgentIntegrationID: claims.Execution.AgentIntegrationID, AgentInstallationID: claims.Execution.AgentInstallationID,
		AgentRepositoryID: claims.Execution.AgentRepositoryID, SourceDigest: req.SourceDigest,
		AgentTaskContextSHA256: claims.Execution.AgentTaskContextSHA256,
		CommitSHA:              req.CommitSHA, CorrelationID: claims.Execution.CorrelationID, Deadline: req.Deadline.UTC()},
		state: workloadjournal.Failed, result: result, output: output, logs: []byte(message)}
}

func (b *ProcessBackend) recordFactoryManifestFailure(claims TicketClaims, req StartRequest) {
	completed := b.config.Now().UTC()
	output := &boundedOutput{limit: b.config.MaxOutput}
	_, _ = output.Write([]byte("[Hako] factory manifest rejected for this trigger\n"))
	identity := claims.Identity.Command()
	result := workloadjobs.WorkloadResult{SchemaVersion: 1, TenantID: domain.TenantID(identity.TenantID),
		WorkloadRunID: domain.WorkloadRunID(identity.WorkloadRunID), AttemptID: identity.AttemptID, Generation: identity.Generation,
		ResourcePlaneID: domain.ResourcePlaneID(identity.ResourcePlaneID), CommitSHA: req.CommitSHA,
		CorrelationID: claims.Execution.CorrelationID,
		Status:        domain.WorkloadFailed, ExitCode: 1, ErrorCode: "factory_manifest_invalid", CompletedAt: completed}
	b.attempt = &processAttempt{claims: claims, plan: ExecutionPlan{Identity: identity, SourceDigest: req.SourceDigest,
		CommitSHA: req.CommitSHA, CorrelationID: claims.Execution.CorrelationID, Deadline: req.Deadline.UTC()}, state: workloadjournal.Failed, result: result, output: output,
		logs: []byte("[Hako] factory manifest rejected for this trigger\n")}
}

func (b *ProcessBackend) Status(_ context.Context, claims TicketClaims) (workloadjournal.ExecutionState, error) {
	if b == nil || claims.Operation != OperationStatus {
		return "", ErrAgentTicket
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.attempt
	if !matchesAttempt(a, claims) {
		return "", ErrAttemptNotFound
	}
	return a.state, nil
}

func (b *ProcessBackend) Result(ctx context.Context, claims TicketClaims) (workloadjobs.WorkloadResult, error) {
	if b == nil || ctx == nil || claims.Operation != OperationResult {
		return workloadjobs.WorkloadResult{}, ErrAgentTicket
	}
	b.mu.Lock()
	a := b.attempt
	if !matchesAttempt(a, claims) {
		b.mu.Unlock()
		return workloadjobs.WorkloadResult{}, ErrAttemptNotFound
	}
	if !terminalAgentState(a.state) {
		b.mu.Unlock()
		return workloadjobs.WorkloadResult{}, ErrAgentBusy
	}
	result := cloneWorkloadResult(a.result)
	b.mu.Unlock()
	return result, nil
}

func (b *ProcessBackend) Logs(ctx context.Context, claims TicketClaims) ([]byte, error) {
	if b == nil || ctx == nil || claims.Operation != OperationLogs {
		return nil, ErrAgentTicket
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.attempt
	if !matchesAttempt(a, claims) {
		return nil, ErrAttemptNotFound
	}
	if !terminalAgentState(a.state) {
		return nil, ErrAgentBusy
	}
	return append([]byte(nil), a.logs...), nil
}

func sameAgentExecutionBinding(left, right ExecutionBinding) bool {
	return left.Kind == domain.WorkloadAgent && right.Kind == domain.WorkloadAgent &&
		left.AgentIntegrationID == right.AgentIntegrationID && left.AgentInstallationID == right.AgentInstallationID &&
		left.AgentRepositoryID == right.AgentRepositoryID && left.AgentTaskContextSHA256 == right.AgentTaskContextSHA256 &&
		left.SourceDigest == right.SourceDigest && left.CommitSHA == right.CommitSHA && left.TriggerEvent == right.TriggerEvent &&
		left.TriggerBranch == right.TriggerBranch && left.CorrelationID == right.CorrelationID &&
		left.JobMemoryLimitMB == right.JobMemoryLimitMB && left.JobCPULimitMillis == right.JobCPULimitMillis && left.Deadline.Equal(right.Deadline)
}

func (b *ProcessBackend) ChangeBundle(ctx context.Context, claims TicketClaims) ([]byte, error) {
	if b == nil || ctx == nil || claims.Operation != OperationChanges {
		return nil, ErrAgentTicket
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.attempt
	if !matchesAttempt(a, claims) || a.claims.Execution == nil || claims.Execution == nil || !sameAgentExecutionBinding(*a.claims.Execution, *claims.Execution) {
		return nil, ErrAttemptNotFound
	}
	if !terminalAgentState(a.state) {
		return nil, ErrAgentBusy
	}
	if len(a.changeBundle) > maxAgentChangeBundleBytes {
		return nil, ErrAttemptConflict
	}
	return append([]byte(nil), a.changeBundle...), nil
}

// Result is an idempotent snapshot of the completed attempt. Copy pointer
// fields so a protocol adapter or caller cannot mutate the backend's cached
// result and change what a later retry observes.
func cloneWorkloadResult(result workloadjobs.WorkloadResult) workloadjobs.WorkloadResult {
	if result.LogArtifact != nil {
		artifact := *result.LogArtifact
		result.LogArtifact = &artifact
	}
	if result.ChangeBundle != nil {
		artifact := *result.ChangeBundle
		result.ChangeBundle = &artifact
	}
	return result
}

func terminalAgentState(state workloadjournal.ExecutionState) bool {
	switch state {
	case workloadjournal.Succeeded, workloadjournal.Failed, workloadjournal.Cancelled, workloadjournal.TimedOut:
		return true
	default:
		return false
	}
}

func (b *ProcessBackend) Close(ctx context.Context) error {
	if b == nil || ctx == nil {
		return ErrExecutionPlan
	}
	b.mu.Lock()
	b.closed = true
	b.cancel()
	b.mu.Unlock()
	done := make(chan struct{})
	go func() {
		b.waitGroup.Wait()
		close(done)
	}()
	select {
	case <-done:
		b.mu.Lock()
		if b.attempt != nil {
			clear(b.attempt.changeBundle)
			b.attempt.changeBundle = nil
		}
		b.mu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *ProcessBackend) wait(a *processAttempt, processCtx context.Context, process ManagedProcess) {
	defer b.waitGroup.Done()
	exitCode, waitErr := process.Wait()
	var secrets []string
	if provider, ok := process.(interface{ SecretValues() []string }); ok {
		secrets = provider.SecretValues()
	}
	defer func() {
		for i := range secrets {
			secrets[i] = ""
		}
	}()
	completed := b.config.Now().UTC()
	state := workloadjournal.Succeeded
	errorCode := ""
	if errors.Is(processCtx.Err(), context.DeadlineExceeded) || errors.Is(waitErr, context.DeadlineExceeded) {
		state, exitCode, errorCode = workloadjournal.TimedOut, 124, "job_timeout"
	} else if errors.Is(processCtx.Err(), context.Canceled) {
		state, exitCode, errorCode = workloadjournal.Cancelled, 130, "cancelled"
	} else if waitErr != nil || exitCode != 0 {
		state, errorCode = workloadjournal.Failed, "test_failed"
		if exitCode == 0 {
			exitCode = 1
		}
	}
	logs, truncated := a.output.snapshot()
	a.output.clear()
	if truncated {
		// Do not retain a prefix that could end in the middle of a secret.
		logs = []byte("[Hako Agent] output limit exceeded; logs withheld\n")
	}
	logs = fake.RedactJobLogs(logs, secrets)
	if len(a.modelCredential) != 0 {
		logs = bytes.ReplaceAll(logs, a.modelCredential, []byte("[REDACTED]"))
	}
	if len(logs) > maxAgentLogBytes {
		logs = []byte("[Hako Agent] redacted logs exceeded the transfer limit; logs withheld\n")
	}
	result := workloadjobs.WorkloadResult{SchemaVersion: 1, TenantID: domain.TenantID(a.plan.Identity.TenantID),
		WorkloadRunID: domain.WorkloadRunID(a.plan.Identity.WorkloadRunID), AttemptID: a.plan.Identity.AttemptID,
		Generation: a.plan.Identity.Generation, ResourcePlaneID: domain.ResourcePlaneID(a.plan.Identity.ResourcePlaneID),
		CommitSHA: a.plan.CommitSHA, CorrelationID: a.plan.CorrelationID, Status: domain.WorkloadRunState(state), ExitCode: exitCode, ErrorCode: errorCode, CompletedAt: completed}
	if pipelineProcess, ok := process.(interface {
		PipelineResults() []workloadjobs.WorkloadPipelineResult
	}); ok {
		result.PipelineResults = pipelineProcess.PipelineResults()
	}
	if changeProvider, ok := process.(interface{ ChangesArchive() []byte }); ok {
		changes := changeProvider.ChangesArchive()
		if len(changes) > maxAgentChangeBundleBytes {
			clear(changes)
			result.Status, result.ExitCode, result.ErrorCode = domain.WorkloadFailed, 1, "agent_changes_invalid"
		} else {
			a.changeBundle = append([]byte(nil), changes...)
			clear(changes)
		}
	}
	if workloadjobs.ValidateResult(result) != nil {
		result.Status, result.ExitCode, result.ErrorCode, result.LogArtifact = domain.WorkloadFailed, 1, "agent_result_invalid", nil
	}
	b.mu.Lock()
	a.state = workloadjournal.ExecutionState(result.Status)
	a.result = result
	a.logs = append([]byte(nil), logs...)
	clear(a.modelCredential)
	a.modelCredential = nil
	b.mu.Unlock()
	a.cancel()
}

func matchesAttempt(attempt *processAttempt, claims TicketClaims) bool {
	return attempt != nil && attempt.claims.MicroVMID == claims.MicroVMID && attempt.claims.Identity.Command() == claims.Identity.Command()
}

type boundedOutput struct {
	mu        sync.Mutex
	limit     int
	data      []byte
	truncated bool
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	available := w.limit - len(w.data)
	if available > 0 {
		n := len(p)
		if n > available {
			n = available
		}
		w.data = append(w.data, p[:n]...)
	}
	if len(p) > available {
		w.truncated = true
	}
	return len(p), nil
}

func (w *boundedOutput) snapshot() ([]byte, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.data...), w.truncated
}

func (w *boundedOutput) clear() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	clear(w.data)
	w.data = nil
}

// GoTestProcessFactory deliberately runs one fixed command without a shell.
// Lambda MicroVM is the isolation boundary; this process receives a minimal
// environment and is killed as a process group on cancellation/deadline.
type GoTestProcessFactory struct {
	GoBinary       string
	GitBinary      string
	GoCache        string
	ModuleCache    string
	JobServices    JobServiceProvisioner
	EgressPolicy   JobEgressPolicy
	ResourceLimits JobProcessResourceLimiter
	// CommandUID/GID drop repository-controlled commands below the trusted
	// Agent process. Both must be set together; zero/zero preserves the caller
	// identity for local development and tests.
	CommandUID uint32
	CommandGID uint32
}

func (f GoTestProcessFactory) SupportsJobServices() bool {
	return f.JobServices != nil
}

func (f GoTestProcessFactory) Start(ctx context.Context, plan ExecutionPlan, output io.Writer) (ManagedProcess, error) {
	if plan.Kind == domain.WorkloadAgent {
		return nil, ErrAgentExecutorUnavailable
	}
	repository, err := filepath.EvalSymlinks(plan.RepositoryPath)
	if err != nil {
		return nil, ErrExecutionPlan
	}
	repository, err = filepath.Abs(repository)
	if err != nil || repository == string(filepath.Separator) || strings.ContainsAny(repository, "\r\n,\\") {
		return nil, ErrExecutionPlan
	}
	if f.EgressPolicy != nil {
		if err := f.EgressPolicy.Enforce(ctx); err != nil {
			return nil, ErrExecutionPlan
		}
	}
	info, err := os.Stat(repository)
	if err != nil || !info.IsDir() {
		return nil, ErrExecutionPlan
	}
	plan.RepositoryPath = repository
	if !validIdentity(plan.Identity) || !protocolDigest.MatchString(plan.SourceDigest) || !protocolCommit.MatchString(plan.CommitSHA) ||
		verifyInstalledExecutionSource(ctx, plan, workloadsource.DefaultMaxArchiveBytes) != nil {
		return nil, ErrExecutionPlan
	}
	if len(plan.FactoryPipelines) > 0 {
		return f.startFactoryPipelines(ctx, plan, output)
	}
	goBinary := f.GoBinary
	if goBinary == "" {
		goBinary = "/usr/local/go/bin/go"
	}
	if !filepath.IsAbs(goBinary) {
		return nil, ErrExecutionPlan
	}
	credential, err := commandCredential(f.CommandUID, f.CommandGID)
	if err != nil {
		return nil, ErrExecutionPlan
	}
	cache := f.GoCache
	if cache == "" {
		cache = "/tmp/hako-go-cache"
	}
	env := []string{"PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "TMPDIR=/tmp", "GOCACHE=" + cache,
		"GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOMAXPROCS=2"}
	if f.ModuleCache != "" {
		moduleCache, err := filepath.EvalSymlinks(f.ModuleCache)
		if err != nil {
			return nil, ErrExecutionPlan
		}
		moduleInfo, err := os.Stat(moduleCache)
		if err != nil || !moduleInfo.IsDir() {
			return nil, ErrExecutionPlan
		}
		env = append(env, "GOMODCACHE="+moduleCache)
	}
	cmd := exec.CommandContext(ctx, goBinary, "test", "./...")
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = repository, env, output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: credential}
	var resourceScope JobProcessResourceScope
	if f.CommandUID != 0 || f.CommandGID != 0 {
		resourceScope, err = f.openResourceScope(ctx, plan.JobMemoryLimitMB, plan.JobCPULimitMillis)
		if err != nil {
			return nil, ErrExecutionPlan
		}
		if err := attachJobProcessScope(cmd.SysProcAttr, resourceScope); err != nil {
			closeJobResourceScope(resourceScope)
			return nil, ErrExecutionPlan
		}
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		if resourceScope != nil {
			closeJobResourceScope(resourceScope)
		}
		return nil, ErrAgentBusy
	}
	return &execManagedProcess{cmd: cmd, scope: resourceScope}, nil
}

func (f GoTestProcessFactory) startFactoryPipelines(ctx context.Context, plan ExecutionPlan, output io.Writer) (ManagedProcess, error) {
	if ctx == nil || output == nil || len(plan.FactoryPipelines) == 0 || len(plan.FactoryPipelines) > factoryconfig.MaxPipelines {
		return nil, ErrExecutionPlan
	}
	previousName := ""
	for _, pipeline := range plan.FactoryPipelines {
		if factoryconfig.ValidateExecutionPlan(pipeline) != nil || pipeline.RuntimeClass != "standard" ||
			pipeline.Network != "registry-only" || (len(pipeline.Services) != 0 && f.JobServices == nil) ||
			(previousName != "" && pipeline.Pipeline <= previousName) {
			// Job Service containers require the separate Job/attempt-scoped
			// provisioner; Workspace Service identities are never accepted here.
			return nil, ErrExecutionPlan
		}
		previousName = pipeline.Pipeline
	}
	process := &factoryPipelineProcess{done: make(chan processExit, 1)}
	go func() {
		var result processExit
		pipelineResults := make([]workloadjobs.WorkloadPipelineResult, 0, len(plan.FactoryPipelines))
		for pipelineIndex, pipeline := range plan.FactoryPipelines {
			pipelineCtx, cancel := context.WithTimeout(ctx, time.Duration(pipeline.TimeoutSecond)*time.Second)
			_, _ = fmt.Fprintf(output, "[Hako] pipeline %s\n", pipeline.Pipeline)
			pipelineResult := workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "succeeded"}
			var resourceScope JobProcessResourceScope
			if f.CommandUID != 0 || f.CommandGID != 0 {
				memoryMB, cpuMillis, budgetErr := pipelineProcessBudget(pipeline)
				if budgetErr == nil {
					resourceScope, budgetErr = f.openResourceScope(pipelineCtx, memoryMB, cpuMillis)
				}
				if budgetErr != nil {
					result = processExit{code: 1, err: ErrJobResourceLimitsUnavailable}
					pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "resource_limits_unavailable"}
				}
			}
			var serviceSession JobServiceSession
			serviceEnvironment := []string(nil)
			var pipelineSecrets []string
			if result.err == nil && len(pipeline.Services) != 0 {
				var err error
				serviceSession, err = f.JobServices.Start(pipelineCtx, plan.Identity, pipeline)
				if err != nil {
					if errors.Is(err, ErrJobServiceCleanup) {
						result = processExit{code: 1, err: ErrJobServiceCleanup}
						pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "service_cleanup_incomplete"}
					} else {
						result = processExit{code: 1, err: ErrJobServicesUnavailable}
						pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "services_unavailable"}
					}
				} else {
					serviceEnvironment = serviceSession.Environment()
					pipelineSecrets = serviceSession.SecretValues()
					process.addSecrets(pipelineSecrets)
				}
			}
			for _, command := range pipeline.Commands {
				if result.err != nil {
					break
				}
				_, _ = fmt.Fprintf(output, "[Hako] step %s\n", command.Step)
				executable := command.Executable
				if command.Executable == "/usr/local/go/bin/go" && f.GoBinary != "" {
					if !filepath.IsAbs(f.GoBinary) {
						result = processExit{code: 1, err: ErrExecutionPlan}
						pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "execution_plan_invalid"}
						break
					}
					executable = f.GoBinary
				}
				env := []string{"PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "TMPDIR=/tmp", "GOMAXPROCS=2"}
				switch command.Step {
				case "go-test", "go-vet":
					cache := f.GoCache
					if cache == "" {
						cache = "/tmp/hako-go-cache"
					}
					env = append(env, "GOCACHE="+cache, "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off")
					if f.ModuleCache != "" {
						moduleCache, err := filepath.EvalSymlinks(f.ModuleCache)
						if err != nil {
							result = processExit{code: 1, err: ErrExecutionPlan}
							pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "execution_plan_invalid"}
							break
						}
						info, err := os.Stat(moduleCache)
						if err != nil || !info.IsDir() {
							result = processExit{code: 1, err: ErrExecutionPlan}
							pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "execution_plan_invalid"}
							break
						}
						env = append(env, "GOMODCACHE="+moduleCache)
					}
				case "npm-test", "npm-build":
					env = append(env, "NPM_CONFIG_UPDATE_NOTIFIER=false", "NPM_CONFIG_FUND=false")
				case "python-test":
					env = append(env, "PYTHONNOUSERSITE=1", "PYTHONDONTWRITEBYTECODE=1")
				}
				env = append(env, serviceEnvironment...)
				if result.err != nil {
					for i := range env {
						env[i] = ""
					}
					break
				}
				var diagnosticOutput *boundedOutput
				commandOutput := output
				if command.Step == "go-vet" || command.Step == "golangci-lint" {
					diagnosticOutput = &boundedOutput{limit: maxLintDiagnosticOutput}
					commandOutput = io.MultiWriter(output, diagnosticOutput)
				}
				if err := runCatalogCommand(pipelineCtx, plan.RepositoryPath, executable, command.Args, env, commandOutput, f.CommandUID, f.CommandGID, resourceScope); err != nil {
					if termination, pipelineOutcome, terminated := pipelineContextExit(pipeline.Pipeline, pipelineCtx.Err()); terminated {
						result, pipelineResult = termination, pipelineOutcome
					} else if termination, pipelineOutcome, terminated := pipelineContextExit(pipeline.Pipeline, ctx.Err()); terminated {
						result, pipelineResult = termination, pipelineOutcome
					} else {
						code := catalogExitCode(err)
						result = processExit{code: code, err: err}
						pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: code, ErrorCode: "step_failed"}
						if diagnosticOutput != nil {
							captured, truncated := diagnosticOutput.snapshot()
							if !truncated {
								pipelineResult.Annotations = extractLintAnnotations(plan.RepositoryPath, captured, pipelineSecrets)
							}
							clear(captured)
						}
					}
					for i := range env {
						env[i] = ""
					}
					if diagnosticOutput != nil {
						diagnosticOutput.clear()
					}
					break
				}
				if diagnosticOutput != nil {
					diagnosticOutput.clear()
				}
				for i := range env {
					env[i] = ""
				}
			}
			for i := range serviceEnvironment {
				serviceEnvironment[i] = ""
			}
			for i := range pipelineSecrets {
				pipelineSecrets[i] = ""
			}
			cancel()
			if serviceSession != nil {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
				cleanupErr := serviceSession.Close(cleanupCtx)
				cleanupCancel()
				if cleanupErr != nil {
					result = processExit{code: 1, err: ErrJobServiceCleanup}
					pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "service_cleanup_incomplete"}
				}
			}
			if resourceScope != nil {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
				cleanupErr := resourceScope.Close(cleanupCtx)
				cleanupCancel()
				resourceScope = nil
				if cleanupErr != nil {
					result = processExit{code: 1, err: ErrJobResourceLimitsUnavailable}
					pipelineResult = workloadjobs.WorkloadPipelineResult{Name: pipeline.Pipeline, Status: "failed", ExitCode: 1, ErrorCode: "resource_limits_cleanup_failed"}
				}
			}
			if result.err == nil && ctx.Err() != nil {
				result, pipelineResult, _ = pipelineContextExit(pipeline.Pipeline, ctx.Err())
			}
			pipelineResults = append(pipelineResults, pipelineResult)
			if result.err != nil || ctx.Err() != nil {
				if ctx.Err() != nil {
					if errors.Is(ctx.Err(), context.DeadlineExceeded) {
						result = processExit{code: 124, err: context.DeadlineExceeded}
					} else {
						result = processExit{code: 130, err: context.Canceled}
					}
				}
				for _, skipped := range plan.FactoryPipelines[pipelineIndex+1:] {
					pipelineResults = append(pipelineResults, workloadjobs.WorkloadPipelineResult{Name: skipped.Pipeline, Status: "skipped"})
				}
				break
			}
		}
		process.setResults(pipelineResults)
		process.done <- result
	}()
	return process, nil
}

type processExit struct {
	code int
	err  error
}

func pipelineContextExit(name string, cause error) (processExit, workloadjobs.WorkloadPipelineResult, bool) {
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		return processExit{code: 124, err: context.DeadlineExceeded},
			workloadjobs.WorkloadPipelineResult{Name: name, Status: "timed_out", ExitCode: 124, ErrorCode: "pipeline_timeout"}, true
	case errors.Is(cause, context.Canceled):
		return processExit{code: 130, err: context.Canceled},
			workloadjobs.WorkloadPipelineResult{Name: name, Status: "cancelled", ExitCode: 130, ErrorCode: "cancelled"}, true
	default:
		return processExit{}, workloadjobs.WorkloadPipelineResult{}, false
	}
}

type factoryPipelineProcess struct {
	done    chan processExit
	mu      sync.RWMutex
	results []workloadjobs.WorkloadPipelineResult
	secrets []string
}

func (p *factoryPipelineProcess) setResults(results []workloadjobs.WorkloadPipelineResult) {
	p.mu.Lock()
	p.results = clonePipelineResults(results)
	p.mu.Unlock()
}

func (p *factoryPipelineProcess) PipelineResults() []workloadjobs.WorkloadPipelineResult {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return clonePipelineResults(p.results)
}

func clonePipelineResults(results []workloadjobs.WorkloadPipelineResult) []workloadjobs.WorkloadPipelineResult {
	cloned := append([]workloadjobs.WorkloadPipelineResult(nil), results...)
	for i := range cloned {
		cloned[i].Annotations = append([]domain.WorkloadCheckAnnotation(nil), results[i].Annotations...)
	}
	return cloned
}

func extractLintAnnotations(repository string, output []byte, secrets []string) []domain.WorkloadCheckAnnotation {
	if repository == "" || len(output) == 0 || len(output) > maxLintDiagnosticOutput {
		return nil
	}
	redacted := fake.RedactJobLogs(output, secrets)
	defer clear(redacted)
	root, err := filepath.EvalSymlinks(repository)
	if err != nil {
		return nil
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(redacted), "\n")
	capacity := len(lines)
	if capacity > githubapp.MaxCheckAnnotations {
		capacity = githubapp.MaxCheckAnnotations
	}
	annotations := make([]domain.WorkloadCheckAnnotation, 0, capacity)
	for _, line := range lines {
		if len(annotations) == githubapp.MaxCheckAnnotations {
			break
		}
		matches := lintDiagnosticPattern.FindStringSubmatch(strings.TrimSpace(line))
		if matches == nil {
			continue
		}
		path, ok := repositoryDiagnosticPath(root, matches[1])
		if !ok {
			continue
		}
		lineNumber, err := strconv.Atoi(matches[2])
		if err != nil || lineNumber < 1 {
			continue
		}
		column := 0
		if matches[3] != "" {
			column, err = strconv.Atoi(matches[3])
			if err != nil || column < 1 || column > 65535 {
				continue
			}
		}
		message := truncateDiagnostic(matches[4], maxLintDiagnosticBytes)
		if message == "" || message == "[REDACTED]" {
			continue
		}
		annotation := domain.WorkloadCheckAnnotation{Path: path, StartLine: lineNumber, EndLine: lineNumber,
			StartColumn: column, EndColumn: column, AnnotationLevel: "failure", Message: message, Title: "Static analysis"}
		if githubapp.ValidateCheckAnnotation(githubapp.CheckAnnotation{Path: annotation.Path, StartLine: annotation.StartLine,
			EndLine: annotation.EndLine, StartColumn: annotation.StartColumn, EndColumn: annotation.EndColumn,
			AnnotationLevel: annotation.AnnotationLevel, Message: annotation.Message, Title: annotation.Title}) != nil {
			continue
		}
		candidate := append(append([]domain.WorkloadCheckAnnotation(nil), annotations...), annotation)
		encoded, err := json.Marshal(candidate)
		if err != nil || len(encoded) > maxLintAnnotationJSON {
			continue
		}
		annotations = candidate
	}
	if len(annotations) == 0 {
		return nil
	}
	return annotations
}

func repositoryDiagnosticPath(root, path string) (string, bool) {
	if filepath.IsAbs(path) {
		absolute, err := filepath.Abs(filepath.Clean(path))
		if err != nil {
			return "", false
		}
		relative, err := filepath.Rel(root, absolute)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", false
		}
		path = relative
	}
	path = filepath.ToSlash(path)
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." || segment == "" {
			return "", false
		}
	}
	path = strings.TrimPrefix(path, "./")
	path = filepath.ToSlash(filepath.Clean(path))
	if strings.HasPrefix(path, "../") || path == ".." || strings.HasPrefix(path, "/") || !strings.HasSuffix(path, ".go") {
		return "", false
	}
	return path, true
}

func truncateDiagnostic(message string, limit int) string {
	message = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == 0 || r < 0x20 && r != '\t' {
			return ' '
		}
		return r
	}, message))
	if len(message) <= limit {
		return message
	}
	runes := []rune(message)
	for len(runes) > 0 && len(string(runes)) > limit {
		runes = runes[:len(runes)-1]
	}
	return strings.TrimSpace(string(runes))
}

func (p *factoryPipelineProcess) addSecrets(values []string) {
	p.mu.Lock()
	p.secrets = append(p.secrets, values...)
	p.mu.Unlock()
}

func (p *factoryPipelineProcess) SecretValues() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	values := append([]string(nil), p.secrets...)
	for i := range p.secrets {
		p.secrets[i] = ""
	}
	p.secrets = nil
	return values
}

func (p *factoryPipelineProcess) Wait() (int, error) {
	result := <-p.done
	return result.code, result.err
}

func runCatalogCommand(ctx context.Context, directory, executable string, args, env []string, output io.Writer, uid, gid uint32,
	resourceScope JobProcessResourceScope) error {
	credential, err := commandCredential(uid, gid)
	if err != nil {
		return ErrExecutionPlan
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = directory, env, output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: credential}
	if resourceScope != nil {
		if err := attachJobProcessScope(cmd.SysProcAttr, resourceScope); err != nil {
			return ErrJobResourceLimitsUnavailable
		}
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return ErrAgentBusy
	}
	return cmd.Wait()
}

func (f GoTestProcessFactory) openResourceScope(ctx context.Context, memoryMB, cpuMillis int) (JobProcessResourceScope, error) {
	if f.ResourceLimits == nil || memoryMB < 1 || cpuMillis < 1 {
		return nil, ErrJobResourceLimitsUnavailable
	}
	scope, err := f.ResourceLimits.Open(ctx, memoryMB, cpuMillis)
	if err != nil || scope == nil || scope.FileDescriptor() < 0 {
		if scope != nil {
			closeJobResourceScope(scope)
		}
		return nil, ErrJobResourceLimitsUnavailable
	}
	return scope, nil
}

func closeJobResourceScope(scope JobProcessResourceScope) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = scope.Close(ctx)
}

func pipelineProcessBudget(pipeline factoryconfig.ExecutionPlan) (int, int, error) {
	if pipeline.MemoryMB < 1 || pipeline.CPUMillis < 1 {
		return 0, 0, ErrExecutionPlan
	}
	var serviceMemoryBytes int64
	var serviceCPUMillis int64
	for _, name := range pipeline.Services {
		template, err := servicecatalog.Resolve(name)
		if err != nil {
			return 0, 0, ErrExecutionPlan
		}
		serviceMemoryBytes += template.Resources.MemoryBytes
		serviceCPUMillis += int64(template.Resources.MilliCPU)
	}
	const bytesPerMiB = int64(1 << 20)
	serviceMemoryMB := (serviceMemoryBytes + bytesPerMiB - 1) / bytesPerMiB
	processMemoryMB := int64(pipeline.MemoryMB) - serviceMemoryMB
	processCPUMillis := int64(pipeline.CPUMillis) - serviceCPUMillis
	if processMemoryMB < 1 || processCPUMillis < 1 {
		return 0, 0, ErrExecutionPlan
	}
	return int(processMemoryMB), int(processCPUMillis), nil
}

func commandCredential(uid, gid uint32) (*syscall.Credential, error) {
	if uid == 0 && gid == 0 {
		return nil, nil
	}
	if uid < 1000 || gid < 1000 || uid != gid {
		return nil, ErrExecutionPlan
	}
	return &syscall.Credential{Uid: uid, Gid: gid, Groups: []uint32{}}, nil
}

func catalogExitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

type execManagedProcess struct {
	cmd   *exec.Cmd
	scope JobProcessResourceScope
}

func (p *execManagedProcess) Wait() (int, error) {
	err := p.cmd.Wait()
	if p.scope != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		closeErr := p.scope.Close(ctx)
		cancel()
		if closeErr != nil {
			return 1, ErrJobResourceLimitsUnavailable
		}
		p.scope = nil
	}
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), ErrProcessExit
	}
	return 1, fmt.Errorf("wait for Workload process: %w", err)
}

var _ Backend = (*ProcessBackend)(nil)
