//go:build integration

package workloadcontroller

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/dsql"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/testutil"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

func TestSubprocessSnapshotAdopterPersistsThenFencedAdopts(t *testing.T) {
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
		{`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_snap_adopt','Snapshot',$1)`, []any{now}},
		{`INSERT INTO resource_planes(id,provider,region,capabilities_json) VALUES ('rp_snap_adopt','aws','ap-northeast-1','{}')`, nil},
		{`INSERT INTO workload_runs(id,tenant_id,kind,runtime_class,trust_level,desired_state,state,resource_plane_id,idempotency_key,request_hash,timeout_seconds,timeout_at,revision,created_at,updated_at,subprocess_type)
			VALUES ('run_snap_adopt','tenant_snap_adopt','agent','standard','untrusted','running','running','rp_snap_adopt','key_snap_adopt','hash_snap_adopt',600,$1,1,$2,$2,'speckit')`, []any{now.Add(10 * time.Minute), now}},
		{`INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
			VALUES ('attempt_snap_adopt','tenant_snap_adopt','run_snap_adopt',1,1,'rp_snap_adopt','token_snap_adopt','running',$1,$1)`, []any{now}},
	} {
		if _, err := pool.Exec(ctx, query.sql, query.args...); err != nil {
			t.Fatal(err)
		}
	}
	var runRevision int64
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		var err error
		runRevision, err = workloads.ClaimCheckpointLease(ctx, tx, domain.TenantID("tenant_snap_adopt"), domain.WorkloadRunID("run_snap_adopt"),
			"attempt_snap_adopt", "owner_snap_adopt", 1, 1, now, time.Minute)
		return struct{}{}, err
	}); err != nil || runRevision != 2 {
		t.Fatalf("claim snapshot lease revision=%d err=%v", runRevision, err)
	}
	store := workloadagentcore.NewMemorySubprocessSnapshotStore()
	adopter := &SubprocessSnapshotAdopter{Pool: pool, Policy: transaction.DefaultPolicy(), Store: store}
	snapshot := workloadagentcore.SubprocessSnapshot{SchemaVersion: 1, TenantID: "tenant_snap_adopt", RunID: "run_snap_adopt",
		AttemptID: "attempt_snap_adopt", Generation: 1, Revision: 1,
		Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"}, WorkflowRunID: "workflow_1",
		State: workloadagentcore.ProcessRunning, CurrentStep: "specify", UpdatedAt: now.Add(time.Second)}
	ref, err := adopter.SaveAndAdopt(ctx, snapshot, workloads.SubprocessSnapshotAdoption{TenantID: "tenant_snap_adopt", RunID: "run_snap_adopt",
		RunRevision: runRevision, SnapshotRevision: 1, AttemptID: "attempt_snap_adopt", Generation: 1, LeaseOwner: "owner_snap_adopt", Now: now.Add(2 * time.Second)})
	if err != nil {
		t.Fatalf("save and adopt Subprocess snapshot: %v", err)
	}
	encodedRef, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	var storedRef string
	var storedSnapshotRevision int64
	var leaseOwner *string
	if err := pool.QueryRow(ctx, `SELECT subprocess_state_ref,subprocess_state_revision,checkpoint_lease_owner FROM workload_runs WHERE id='run_snap_adopt'`).
		Scan(&storedRef, &storedSnapshotRevision, &leaseOwner); err != nil || storedRef != string(encodedRef) || storedSnapshotRevision != 1 || leaseOwner != nil {
		t.Fatalf("adopted ref=%q snapshot_revision=%d lease_owner=%v err=%v", storedRef, storedSnapshotRevision, leaseOwner, err)
	}
	var outboxCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id='run_snap_adopt' AND event_type='workload_run.subprocess_state_adopted'`).Scan(&outboxCount); err != nil || outboxCount != 1 {
		t.Fatalf("Subprocess adoption outbox count=%d err=%v", outboxCount, err)
	}
	loaded, err := store.Load(ctx, ref)
	if err != nil || loaded.RunID != snapshot.RunID || loaded.CurrentStep != snapshot.CurrentStep {
		t.Fatalf("stored snapshot = %+v err=%v", loaded, err)
	}
	// A delayed duplicate from the old Runtime can see its immutable object,
	// but cannot replace the adopted reference after the lease has been cleared.
	if _, err := adopter.SaveAndAdopt(ctx, snapshot, workloads.SubprocessSnapshotAdoption{TenantID: "tenant_snap_adopt", RunID: "run_snap_adopt",
		RunRevision: runRevision, SnapshotRevision: 1, AttemptID: "attempt_snap_adopt", Generation: 1, LeaseOwner: "owner_snap_adopt", Now: now.Add(3 * time.Second)}); err == nil {
		t.Fatal("accepted a delayed snapshot adoption after its lease was consumed")
	}
	var adoptedOutboxCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id='run_snap_adopt' AND event_type='workload_run.subprocess_state_adopted'`).
		Scan(&adoptedOutboxCount); err != nil || adoptedOutboxCount != 1 {
		t.Fatalf("stale adoption changed outbox count=%d err=%v", adoptedOutboxCount, err)
	}
}
