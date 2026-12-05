//go:build integration

package workloadcontroller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/store/dsql"
	"github.com/mo3789530/hako/internal/testutil"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

func TestDSQLSubprocessResumeBrokerResolvesOnlyRecordedDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := testutil.NewIsolatedPostgres(t)
	if err := dsql.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, query := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_resume','Resume',$1)`, []any{now}},
		{`INSERT INTO users(id,cognito_subject,email,created_at) VALUES ('usr_resume','resume-subject','',$1)`, []any{now}},
		{`INSERT INTO resource_planes(id,provider,region,capabilities_json) VALUES ('rp_resume','aws','ap-northeast-1','{}')`, nil},
	} {
		if _, err := pool.Exec(ctx, query.sql, query.args...); err != nil {
			t.Fatal(err)
		}
	}
	archive := []byte("workflow checkpoint archive")
	archiveDigest := sha256.Sum256(archive)
	commit := strings.Repeat("a", 40)
	sourceDigest := strings.Repeat("b", 64)
	manifest := workloadagentcore.CheckpointManifest{SchemaVersion: 2, TenantID: "tenant_resume", RunID: "run_resume", AttemptID: "attempt_old",
		Generation: "generation-001", Subprocess: workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"}, CommitSHA: commit,
		SourceSHA256: sourceDigest, ArchiveSHA256: hex.EncodeToString(archiveDigest[:]), ArchiveBytes: int64(len(archive))}
	checkpoints := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	checkpointRef, err := checkpoints.Save(ctx, workloadagentcore.SaveCheckpointRequest{Manifest: manifest, Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: "tenant_resume", RunID: "run_resume", AttemptID: "attempt_old",
		Generation: 1, Revision: 4, Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_resume",
		State: workloadagentcore.ProcessWaiting, CurrentStep: "review_spec", Approval: &workloadagentcore.SubprocessApproval{ID: "approval_resume", Revision: 4, Summary: "Review specification"}, UpdatedAt: now}
	snapshotRef, err := snapshots.Save(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	checkpointJSON, _ := checkpointRef.JSON()
	snapshotJSON, _ := json.Marshal(snapshotRef)
	for _, query := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO workload_runs(id,tenant_id,kind,runtime_class,trust_level,desired_state,state,resource_plane_id,idempotency_key,request_hash,timeout_seconds,timeout_at,revision,created_at,updated_at,subprocess_type,subprocess_version,commit_sha,checkpoint_ref,checkpoint_attempt_id,checkpoint_generation,subprocess_state_ref,subprocess_state_revision,subprocess_state_attempt_id,subprocess_state_generation)
			VALUES ('run_resume','tenant_resume','agent','standard','untrusted','running','running','rp_resume','key_resume','hash_resume',600,$1,7,$2,$2,'speckit','1',$3,$4,'attempt_old',1,$5,4,'attempt_old',1)`, []any{now.Add(10 * time.Minute), now, commit, string(checkpointJSON), string(snapshotJSON)}},
		{`INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
			VALUES ('attempt_old','tenant_resume','run_resume',1,1,'rp_resume','token_old','succeeded',$1,$1),
			('attempt_new','tenant_resume','run_resume',2,2,'rp_resume','token_new','running',$1,$1)`, []any{now}},
		{`INSERT INTO workload_subprocess_approval_decisions(tenant_id,workload_run_id,approval_id,snapshot_revision,decision,approver_user_id,decided_at)
			VALUES ('tenant_resume','run_resume','approval_resume',4,'approve','usr_resume',$1)`, []any{now}},
	} {
		if _, err := pool.Exec(ctx, query.sql, query.args...); err != nil {
			t.Fatal(err)
		}
	}
	command := workloadagentcore.SubprocessInvocationRequest{Mode: workloadagentcore.SubprocessInvocationStart,
		Command: workloadjournal.Command{TenantID: "tenant_resume", WorkloadRunID: "run_resume", AttemptID: "attempt_new", Generation: 2,
			ResourcePlaneID: "rp_resume", IdempotencyToken: "token_new"}, Subprocess: workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"},
		RepositoryID: 123, CommitSHA: commit, SourceSHA256: sourceDigest, Task: "continue approved workflow"}
	broker := &DSQLSubprocessResumeBroker{Pool: pool, Checkpoints: checkpoints, Snapshots: snapshots}
	request, err := ResolveSubprocessResumeRequest(ctx, broker, command)
	if err != nil || request.Mode != workloadagentcore.SubprocessInvocationResume || request.Resume == nil || request.Resume.Decision != "approve" ||
		request.Resume.WorkflowRunID != "workflow_resume" || !bytes.Equal(request.Resume.Archive, archive) {
		t.Fatalf("resolved resume request = %+v, %v", request, err)
	}
	wrongAttempt := command
	wrongAttempt.Command.IdempotencyToken = "wrong_token"
	if _, err := broker.ResolveApprovedSubprocessResume(ctx, wrongAttempt); err == nil {
		t.Fatal("resume material returned for mismatched attempt token")
	}

	if _, err := pool.Exec(ctx, `UPDATE workload_subprocess_approval_decisions SET decision='reject' WHERE tenant_id='tenant_resume' AND workload_run_id='run_resume'`); err != nil {
		t.Fatal(err)
	}
	request, err = ResolveSubprocessResumeRequest(ctx, broker, command)
	if err != nil || request.Resume.Decision != "reject" {
		t.Fatalf("resolved changed DSQL decision = %+v, %v", request, err)
	}
}
