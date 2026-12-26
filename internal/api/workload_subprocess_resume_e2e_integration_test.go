//go:build integration

package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/auth"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/dsql"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/testutil"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadcontroller"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

func TestSubprocessPublicationApprovalAndFencedResumeEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool := testutil.NewIsolatedPostgres(t)
	if err := dsql.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, query := range []string{
		`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_subprocess_e2e','Subprocess E2E',now())`,
		`INSERT INTO users(id,cognito_subject,email,created_at) VALUES ('usr_subprocess_e2e_owner','subprocess-e2e-owner','',now()),('usr_subprocess_e2e_requester','subprocess-e2e-requester','',now())`,
		`INSERT INTO tenant_members(tenant_id,user_id,role,joined_at) VALUES ('tenant_subprocess_e2e','usr_subprocess_e2e_owner','owner',now()),('tenant_subprocess_e2e','usr_subprocess_e2e_requester','member',now())`,
		`INSERT INTO resource_planes(id,provider,region,capabilities_json) VALUES ('rp_subprocess_e2e','aws','ap-northeast-1','{}')`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	const tenantID = domain.TenantID("tenant_subprocess_e2e")
	const runID = domain.WorkloadRunID("run_subprocess_e2e")
	const planeID = domain.ResourcePlaneID("rp_subprocess_e2e")
	const commitSHA = "0123456789abcdef0123456789abcdef01234567"
	const firstAttemptID = "attempt_subprocess_e2e_1"
	const firstToken = "token_subprocess_e2e_1"
	run := domain.WorkloadRun{ID: runID, TenantID: tenantID, Kind: domain.WorkloadAgent, RequestedBy: "usr_subprocess_e2e_requester",
		CommitSHA: commitSHA, RuntimeClass: "standard", SubprocessType: "speckit", SubprocessVersion: "1",
		TrustLevel: domain.WorkloadUntrusted, ResourcePlaneID: planeID, IdempotencyKey: "subprocess-e2e-run", TimeoutSeconds: 600,
		TimeoutAt: now.Add(10 * time.Minute), CreatedAt: now}
	storedRun, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
		stored, _, err := workloads.CreateOrGet(ctx, tx, run)
		return stored, err
	})
	if err != nil {
		t.Fatalf("create Run: %v", err)
	}
	for _, state := range []domain.WorkloadRunState{domain.WorkloadProvisioning, domain.WorkloadRunning} {
		storedRun, err = transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			return workloads.Transition(ctx, tx, workloads.TransitionInput{TenantID: tenantID, RunID: runID,
				ExpectedRevision: storedRun.Revision, NextState: state, OccurredAt: now})
		})
		if err != nil {
			t.Fatalf("transition Run to %s: %v", state, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
		VALUES ($1,$2,$3,1,1,$4,$5,'running',$6,$6)`, firstAttemptID, tenantID, runID, planeID, firstToken, now); err != nil {
		t.Fatal(err)
	}

	// This is the protocol-v2 paused result produced by the local Runtime adapter.
	sourceArchive := []byte("immutable source archive")
	sourceDigest := sha256.Sum256(sourceArchive)
	archive := []byte("immutable paused workflow checkpoint archive")
	archiveDigest := sha256.Sum256(archive)
	subprocess := workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"}
	command := workloadjournal.Command{TenantID: string(tenantID), WorkloadRunID: string(runID), AttemptID: firstAttemptID,
		Generation: 1, ResourcePlaneID: string(planeID), IdempotencyToken: firstToken}
	start := workloadagentcore.SubprocessInvocationRequest{Mode: workloadagentcore.SubprocessInvocationStart, Command: command,
		Subprocess: subprocess, RepositoryID: 42, CommitSHA: commitSHA, SourceSHA256: hex.EncodeToString(sourceDigest[:]),
		Task: "implement the approved specification", SourceArchive: sourceArchive}
	manifest := workloadagentcore.CheckpointManifest{SchemaVersion: 2, TenantID: string(tenantID), RunID: string(runID), AttemptID: firstAttemptID,
		Generation: "generation-001", Subprocess: subprocess, CommitSHA: commitSHA, SourceSHA256: start.SourceSHA256,
		ArchiveSHA256: hex.EncodeToString(archiveDigest[:]), ArchiveBytes: int64(len(archive))}
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: string(tenantID), RunID: string(runID), AttemptID: firstAttemptID,
		Generation: 1, Revision: 2, Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_e2e_1",
		State: workloadagentcore.ProcessWaiting, CurrentStep: "review_spec",
		Approval: &workloadagentcore.SubprocessApproval{ID: "approval_subprocess_e2e", Revision: 2, Summary: "Review the generated specification"}, UpdatedAt: now}
	paused := workloadagentcore.SubprocessInvocationResult{Attempt: workloadagentcore.SubprocessInvocationPinsFromRequest(start), WorkflowRunID: snapshot.WorkflowRunID,
		Snapshot: snapshot, Manifest: &manifest, Archive: archive}
	checkpoints := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	handoff, err := workloadcontroller.PersistPausedSubprocessResult(ctx, checkpoints, snapshots, start, paused)
	if err != nil {
		t.Fatalf("persist Runtime pause: %v", err)
	}

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "subprocess-e2e-key",
			"n": base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
		}}})
	}))
	defer keys.Close()
	issuer := keys.URL + "/pool"
	verifier, err := auth.NewCognitoVerifier(auth.CognitoVerifierConfig{Issuer: issuer, ClientID: "hako-cli"})
	if err != nil {
		t.Fatal(err)
	}
	hmacKey := []byte(strings.Repeat("k", 32))
	keyResolver := func(_ context.Context, requestedPlane domain.ResourcePlaneID) ([]byte, error) {
		if requestedPlane != planeID {
			return nil, errors.New("unexpected Resource Plane")
		}
		return hmacKey, nil
	}
	handler := NewHandler(verifier, pool, WorkspaceCreateConfig{SubprocessSnapshots: snapshots, SubprocessCheckpoints: checkpoints,
		ResourcePlaneSubprocessHandoffKeyResolver: keyResolver})
	transport := subprocessAPIInProcessTransport{handler: handler}
	publisher, err := workloadcontroller.NewControlPlaneSubprocessHandoffPublisher(workloadcontroller.SubprocessHandoffPublisherConfig{
		Endpoint: "https://control-plane.test", ResourcePlaneID: planeID, HMACKey: hmacKey, Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if err := publisher.Publish(ctx, command, handoff); err != nil {
		t.Fatalf("publish signed handoff through Control Plane API: %v", err)
	}

	apiRequest := func(method, path, subject string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if len(body) != 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+signTenantAPIToken(t, privateKey, issuer, subject, "openid hako/api"))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	statusPath := "/v1/tenants/tenant_subprocess_e2e/workload-runs/run_subprocess_e2e/subprocess"
	status := apiRequest(http.MethodGet, statusPath, "subprocess-e2e-owner", nil)
	if status.Code != http.StatusOK || status.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(status.Body.String(), `"state":"waiting_approval"`) || !strings.Contains(status.Body.String(), `"revision":2`) ||
		strings.Contains(status.Body.String(), handoff.SnapshotRef.SHA256) || strings.Contains(status.Body.String(), "checkpoint_ref") {
		t.Fatalf("published public status = HTTP %d headers=%v body=%s", status.Code, status.Header(), status.Body.String())
	}
	decisionBody, _ := json.Marshal(map[string]any{"decision": "approve", "expected_revision": 2})
	approvalPath := statusPath + "/approvals/approval_subprocess_e2e/decision"
	approved := apiRequest(http.MethodPost, approvalPath, "subprocess-e2e-owner", decisionBody)
	if approved.Code != http.StatusOK || !strings.Contains(approved.Body.String(), `"state":"queued"`) ||
		!strings.Contains(approved.Body.String(), `"duplicate":false`) {
		t.Fatalf("approval response = HTTP %d %s", approved.Code, approved.Body.String())
	}

	// Model the standard Scheduler creating a fresh attempt and the Worker
	// claiming it. The resume broker must bind to this exact newest attempt.
	for _, state := range []domain.WorkloadRunState{domain.WorkloadProvisioning, domain.WorkloadRunning} {
		storedRun, err = transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			return workloads.Transition(ctx, tx, workloads.TransitionInput{TenantID: tenantID, RunID: runID,
				ExpectedRevision: storedRun.Revision, NextState: state, OccurredAt: now.Add(time.Second)})
		})
		if err != nil {
			t.Fatalf("start scheduled resume Run in %s: %v", state, err)
		}
	}
	const secondAttemptID = "attempt_subprocess_e2e_2"
	const secondToken = "token_subprocess_e2e_2"
	if _, err := pool.Exec(ctx, `INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
		VALUES ($1,$2,$3,2,2,$4,$5,'running',$6,$6)`, secondAttemptID, tenantID, runID, planeID, secondToken, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	resumeBase := workloadagentcore.SubprocessInvocationRequest{Mode: workloadagentcore.SubprocessInvocationStart,
		Command: workloadjournal.Command{TenantID: string(tenantID), WorkloadRunID: string(runID), AttemptID: secondAttemptID, Generation: 2,
			ResourcePlaneID: string(planeID), IdempotencyToken: secondToken}, Subprocess: subprocess, RepositoryID: 42,
		CommitSHA: commitSHA, SourceSHA256: start.SourceSHA256, Task: start.Task, SourceArchive: sourceArchive}
	broker, err := workloadcontroller.NewHTTPSubprocessResumeBroker(workloadcontroller.HTTPSubprocessResumeBrokerConfig{
		Endpoint: "https://control-plane.test", ResourcePlaneID: planeID, HMACKey: hmacKey, Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	resume, err := workloadcontroller.ResolveSubprocessResumeRequest(ctx, broker, resumeBase)
	if err != nil || resume.Mode != workloadagentcore.SubprocessInvocationResume || resume.Resume == nil ||
		resume.Resume.WorkflowRunID != "workflow_e2e_1" || resume.Resume.GateStepID != "review-spec" ||
		resume.Resume.ApprovalID != "approval_subprocess_e2e" || resume.Resume.Decision != "approve" || !bytes.Equal(resume.Resume.Archive, archive) {
		t.Fatalf("approved Runtime resume request = %+v err=%v", resume, err)
	}
	if _, err := workloadagentcore.EncodeSubprocessInvocationRequest(resume); err != nil {
		t.Fatalf("resume request is not valid protocol-v2 Runtime input: %v", err)
	}

	// A later generation supersedes the just-validated attempt and fences replay.
	if _, err := pool.Exec(ctx, `INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
		VALUES ('attempt_subprocess_e2e_3',$1,$2,3,3,$3,'token_subprocess_e2e_3','running',$4,$4)`, tenantID, runID, planeID, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := workloadcontroller.ResolveSubprocessResumeRequest(ctx, broker, resumeBase); err == nil {
		t.Fatal("resume broker returned the checkpoint after a newer attempt superseded the request")
	}
}

type subprocessAPIInProcessTransport struct{ handler http.Handler }

func (transport subprocessAPIInProcessTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	clone := request.Clone(request.Context())
	clone.RequestURI = request.URL.RequestURI()
	transport.handler.ServeHTTP(recorder, clone)
	response := recorder.Result()
	response.Request = request
	return response, nil
}
