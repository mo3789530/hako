//go:build integration

package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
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
)

func TestGetWorkloadSubprocessEnforcesVisibilityAndHidesSnapshotReference(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := testutil.NewIsolatedPostgres(t)
	if err := dsql.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, query := range []string{
		`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_subprocess_api','Subprocess API',now())`,
		`INSERT INTO users(id,cognito_subject,email,created_at) VALUES ('usr_subprocess_owner','subprocess-owner','',now()),('usr_subprocess_requester','subprocess-requester','',now()),('usr_subprocess_other','subprocess-other','',now())`,
		`INSERT INTO tenant_members(tenant_id,user_id,role,joined_at) VALUES ('tenant_subprocess_api','usr_subprocess_owner','owner',now()),('tenant_subprocess_api','usr_subprocess_requester','member',now()),('tenant_subprocess_api','usr_subprocess_other','member',now())`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	run := domain.WorkloadRun{ID: "run_subprocess_api", TenantID: "tenant_subprocess_api", Kind: domain.WorkloadAgent,
		RequestedBy: "usr_subprocess_requester", IdempotencyKey: "subprocess-api-run-001", RuntimeClass: "standard",
		SubprocessType: "speckit", SubprocessVersion: "1", TrustLevel: domain.WorkloadUntrusted,
		TimeoutSeconds: 600, TimeoutAt: now.Add(10 * time.Minute), CreatedAt: now}
	storedRun, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
		stored, _, err := workloads.CreateOrGet(ctx, tx, run)
		return stored, err
	})
	if err != nil {
		t.Fatalf("create Run: %v", err)
	}
	for index, state := range []domain.WorkloadRunState{domain.WorkloadProvisioning, domain.WorkloadRunning, domain.WorkloadWaitingApproval} {
		storedRun, err = transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			return workloads.Transition(ctx, tx, workloads.TransitionInput{TenantID: run.TenantID, RunID: run.ID,
				ExpectedRevision: storedRun.Revision, NextState: state, OccurredAt: now.Add(time.Duration(index+1) * time.Second)})
		})
		if err != nil {
			t.Fatalf("transition Run to %s: %v", state, err)
		}
	}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: string(run.TenantID), RunID: string(run.ID),
		AttemptID: "attempt_subprocess_api", Generation: 1, Revision: 2,
		Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1", State: workloadagentcore.ProcessWaiting,
		CurrentStep: "review_spec", Approval: &workloadagentcore.SubprocessApproval{ID: "approval_subprocess_api", Revision: 2, Summary: "Review the specification"},
		UpdatedAt: now}
	ref, err := snapshots.Save(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	encodedRef, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workload_runs SET subprocess_state_ref=$1,subprocess_state_revision=$2,
		subprocess_state_attempt_id=$3,subprocess_state_generation=$4 WHERE tenant_id=$5 AND id=$6`,
		string(encodedRef), ref.Revision, ref.AttemptID, ref.Generation, run.TenantID, run.ID); err != nil {
		t.Fatal(err)
	}
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "tenant-api-key",
			"n": base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
		}}})
	}))
	defer keys.Close()
	issuer := keys.URL + "/pool"
	verifier, err := auth.NewCognitoVerifier(auth.CognitoVerifierConfig{Issuer: issuer, ClientID: "hako-cli"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(verifier, pool, WorkspaceCreateConfig{SubprocessSnapshots: snapshots})
	request := func(subject string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/tenants/tenant_subprocess_api/workload-runs/run_subprocess_api/subprocess", nil)
		req.Header.Set("Authorization", "Bearer "+signTenantAPIToken(t, privateKey, issuer, subject, "openid hako/api"))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	decisionRequest := func(subject, decision string, revision int64) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"decision": decision, "expected_revision": revision})
		req := httptest.NewRequest(http.MethodPost,
			"/v1/tenants/tenant_subprocess_api/workload-runs/run_subprocess_api/subprocess/approvals/approval_subprocess_api/decision", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+signTenantAPIToken(t, privateKey, issuer, subject, "openid hako/api"))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	if _, err := pool.Exec(ctx, `UPDATE workload_runs SET subprocess_state_ref=NULL,subprocess_state_revision=NULL,
		subprocess_state_attempt_id=NULL,subprocess_state_generation=NULL WHERE tenant_id=$1 AND id=$2`, run.TenantID, run.ID); err != nil {
		t.Fatal(err)
	}
	unavailable := request("subprocess-owner")
	if unavailable.Code != http.StatusOK || !strings.Contains(unavailable.Body.String(), `"available":false`) ||
		!strings.Contains(unavailable.Body.String(), `"state":"unavailable"`) {
		t.Fatalf("status without an adopted snapshot = HTTP %d %s", unavailable.Code, unavailable.Body.String())
	}
	if _, err := pool.Exec(ctx, `UPDATE workload_runs SET subprocess_state_ref=$1,subprocess_state_revision=$2,
		subprocess_state_attempt_id=$3,subprocess_state_generation=$4 WHERE tenant_id=$5 AND id=$6`,
		string(encodedRef), ref.Revision, ref.AttemptID, ref.Generation, run.TenantID, run.ID); err != nil {
		t.Fatal(err)
	}
	ownerResponse := request("subprocess-owner")
	if ownerResponse.Code != http.StatusOK || ownerResponse.Header().Get("Cache-Control") != "no-store" ||
		strings.Contains(ownerResponse.Body.String(), string(encodedRef)) || strings.Contains(ownerResponse.Body.String(), ref.SHA256) ||
		!strings.Contains(ownerResponse.Body.String(), `"state":"waiting_approval"`) || !strings.Contains(ownerResponse.Body.String(), `"current_step":"review_spec"`) {
		t.Fatalf("owner subprocess status = HTTP %d headers=%v body=%s", ownerResponse.Code, ownerResponse.Header(), ownerResponse.Body.String())
	}
	if got := request("subprocess-other"); got.Code != http.StatusNotFound {
		t.Fatalf("unrelated member must not inspect subprocess state: HTTP %d %s", got.Code, got.Body.String())
	}
	requesterResponse := request("subprocess-requester")
	if requesterResponse.Code != http.StatusOK || !strings.Contains(requesterResponse.Body.String(), `"available":true`) {
		t.Fatalf("requester subprocess status = HTTP %d %s", requesterResponse.Code, requesterResponse.Body.String())
	}
	if response := decisionRequest("subprocess-requester", "approve", 2); response.Code != http.StatusNotFound {
		t.Fatalf("non-Owner/Admin decided approval: HTTP %d %s", response.Code, response.Body.String())
	}
	if stale := decisionRequest("subprocess-owner", "approve", 1); stale.Code != http.StatusConflict {
		t.Fatalf("stale snapshot revision was accepted: HTTP %d %s", stale.Code, stale.Body.String())
	}
	if missingCheckpoint := decisionRequest("subprocess-owner", "approve", 2); missingCheckpoint.Code != http.StatusConflict {
		t.Fatalf("approval without a restorable checkpoint was accepted: HTTP %d %s", missingCheckpoint.Code, missingCheckpoint.Body.String())
	}
	checkpointRef, err := (workloadagentcore.CheckpointRef{TenantID: string(run.TenantID), RunID: string(run.ID),
		AttemptID: snapshot.AttemptID, Generation: "1", ManifestSHA256: strings.Repeat("c", 64)}).JSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workload_runs SET checkpoint_ref=$1,checkpoint_attempt_id=$2,checkpoint_generation=$3 WHERE tenant_id=$4 AND id=$5`,
		string(checkpointRef), snapshot.AttemptID, snapshot.Generation, run.TenantID, run.ID); err != nil {
		t.Fatal(err)
	}
	approved := decisionRequest("subprocess-owner", "approve", 2)
	if approved.Code != http.StatusOK || !strings.Contains(approved.Body.String(), `"state":"queued"`) ||
		!strings.Contains(approved.Body.String(), `"duplicate":false`) || approved.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Owner approval decision = HTTP %d headers=%v body=%s", approved.Code, approved.Header(), approved.Body.String())
	}
	retry := decisionRequest("subprocess-owner", "approve", 2)
	if retry.Code != http.StatusOK || !strings.Contains(retry.Body.String(), `"duplicate":true`) {
		t.Fatalf("idempotent approval retry = HTTP %d %s", retry.Code, retry.Body.String())
	}
	if conflict := decisionRequest("subprocess-owner", "reject", 2); conflict.Code != http.StatusConflict {
		t.Fatalf("conflicting second decision = HTTP %d %s", conflict.Code, conflict.Body.String())
	}
	var decisionEvents int
	var schedulePayload string
	if err := pool.QueryRow(ctx, `SELECT count(*),max(payload_json::text) FROM outbox_events WHERE aggregate_id=$1 AND event_type='workload_run.schedule_requested'`, run.ID).Scan(&decisionEvents, &schedulePayload); err != nil || decisionEvents != 1 {
		t.Fatalf("approval schedule outbox events=%d err=%v", decisionEvents, err)
	}
	var schedule map[string]any
	if err := json.Unmarshal([]byte(schedulePayload), &schedule); err != nil || len(schedule) < 3 || len(schedule) > 4 ||
		schedule["schema_version"] != float64(1) || schedule["tenant_id"] != string(run.TenantID) ||
		schedule["workload_run_id"] != string(run.ID) {
		t.Fatalf("approval schedule payload is not the standard minimal envelope: %s err=%v", schedulePayload, err)
	}
}
