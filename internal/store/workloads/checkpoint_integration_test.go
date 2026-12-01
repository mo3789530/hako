//go:build integration

package workloads

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/dsql"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/testutil"
)

func TestCheckpointLeaseAndAdoptionAreFencedAndAtomic(t *testing.T) {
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
		{`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_ckpt','Checkpoint',$1)`, []any{now}},
		{`INSERT INTO resource_planes(id,provider,region,capabilities_json) VALUES ('rp_ckpt','aws','ap-northeast-1','{}')`, nil},
		{`INSERT INTO workload_runs(id,tenant_id,kind,runtime_class,trust_level,desired_state,state,resource_plane_id,idempotency_key,request_hash,timeout_seconds,timeout_at,revision,created_at,updated_at,subprocess_type)
			 VALUES ('run_ckpt','tenant_ckpt','agent','standard','untrusted','running','running','rp_ckpt','key_ckpt','hash_ckpt',600,$1,1,$2,$2,'speckit')`, []any{now.Add(10 * time.Minute), now}},
		{`INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
		 VALUES ('attempt_ckpt','tenant_ckpt','run_ckpt',1,1,'rp_ckpt','token_ckpt','running',$1,$1)`, []any{now}},
	} {
		if _, err := pool.Exec(ctx, query.sql, query.args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		agents, total, err := ListByKind(ctx, tx, "tenant_ckpt", "", domain.WorkloadAgent, 10, 0)
		if err != nil || total != 1 || len(agents) != 1 || agents[0].ID != "run_ckpt" {
			t.Fatalf("agent filter total=%d runs=%v err=%v", total, agents, err)
		}
		jobs, total, err := ListByKind(ctx, tx, "tenant_ckpt", "", domain.WorkloadJob, 10, 0)
		if err != nil || total != 0 || len(jobs) != 0 {
			t.Fatalf("job filter total=%d runs=%v err=%v", total, jobs, err)
		}
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		var err error
		revision, err = ClaimCheckpointLease(ctx, tx, domain.TenantID("tenant_ckpt"), domain.WorkloadRunID("run_ckpt"), "attempt_ckpt", "owner_ckpt", 1, 1, now, time.Minute)
		return struct{}{}, err
	}); err != nil || revision != 2 {
		t.Fatalf("claim checkpoint lease revision=%d err=%v", revision, err)
	}
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		_, err := ClaimCheckpointLease(ctx, tx, domain.TenantID("tenant_ckpt"), domain.WorkloadRunID("run_ckpt"), "attempt_ckpt", "other_owner", 1, revision, now.Add(time.Second), time.Minute)
		return struct{}{}, err
	}); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("second lease owner was not fenced: %v", err)
	}
	input := CheckpointAdoption{TenantID: "tenant_ckpt", RunID: "run_ckpt", Revision: revision, AttemptID: "attempt_ckpt",
		Generation: 1, Reference: "s3://bucket/ref", LeaseOwner: "owner_ckpt", SubprocessType: "speckit", SubprocessVersion: "1", Now: now.Add(time.Second)}
	wrongOwner := input
	wrongOwner.LeaseOwner = "other_owner"
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, AdoptCheckpoint(ctx, tx, wrongOwner)
	}); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("checkpoint with a different lease owner was adopted: %v", err)
	}
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, AdoptCheckpoint(ctx, tx, input)
	}); err != nil {
		t.Fatal(err)
	}
	var storedRef string
	var outboxCount int
	if err := pool.QueryRow(ctx, `SELECT checkpoint_ref FROM workload_runs WHERE id='run_ckpt'`).Scan(&storedRef); err != nil || storedRef != input.Reference {
		t.Fatalf("stored checkpoint ref=%q err=%v", storedRef, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id='run_ckpt' AND event_type='workload_run.checkpoint_adopted'`).Scan(&outboxCount); err != nil || outboxCount != 1 {
		t.Fatalf("checkpoint outbox count=%d err=%v", outboxCount, err)
	}
	input.Revision++
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, AdoptCheckpoint(ctx, tx, input)
	}); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("stale adoption err=%v", err)
	}
	var stateLeaseRevision int64
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		var err error
		stateLeaseRevision, err = ClaimCheckpointLease(ctx, tx, "tenant_ckpt", "run_ckpt", "attempt_ckpt", "owner_state", 1, 3, now.Add(2*time.Second), time.Minute)
		return struct{}{}, err
	}); err != nil || stateLeaseRevision != 4 {
		t.Fatalf("claim Subprocess state lease revision=%d err=%v", stateLeaseRevision, err)
	}
	stateReference := `{"tenant_id":"tenant_ckpt","run_id":"run_ckpt","attempt_id":"attempt_ckpt","subprocess_type":"speckit","generation":1,"revision":1,"sha256":"` + strings.Repeat("b", 64) + `"}`
	stateAdoption := SubprocessSnapshotAdoption{TenantID: "tenant_ckpt", RunID: "run_ckpt", RunRevision: stateLeaseRevision,
		SnapshotRevision: 1, AttemptID: "attempt_ckpt", Generation: 1, Reference: stateReference,
		LeaseOwner: "owner_state", Now: now.Add(3 * time.Second)}
	wrongAttemptState := stateAdoption
	wrongAttemptState.AttemptID = "attempt_stale"
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, AdoptSubprocessSnapshot(ctx, tx, wrongAttemptState)
	}); !errors.Is(err, ErrCheckpointConflict) {
		t.Fatalf("adopted Subprocess state from a stale attempt: %v", err)
	}
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, AdoptSubprocessSnapshot(ctx, tx, stateAdoption)
	}); err != nil {
		t.Fatal(err)
	}
	var stateRef string
	var stateRevision int64
	if err := pool.QueryRow(ctx, `SELECT subprocess_state_ref,subprocess_state_revision FROM workload_runs WHERE id='run_ckpt'`).
		Scan(&stateRef, &stateRevision); err != nil || stateRef != stateReference || stateRevision != 1 {
		t.Fatalf("adopted Subprocess state ref=%q revision=%d err=%v", stateRef, stateRevision, err)
	}
	var stateOutboxCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id='run_ckpt' AND event_type='workload_run.subprocess_state_adopted'`).Scan(&stateOutboxCount); err != nil || stateOutboxCount != 1 {
		t.Fatalf("Subprocess state outbox count=%d err=%v", stateOutboxCount, err)
	}
}

func TestPausedProcessCheckpointAdoptionIsAtomic(t *testing.T) {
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
		{`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_pause','Paused',$1)`, []any{now}},
		{`INSERT INTO resource_planes(id,provider,region,capabilities_json) VALUES ('rp_pause','aws','ap-northeast-1','{}')`, nil},
		{`INSERT INTO workload_runs(id,tenant_id,kind,runtime_class,trust_level,desired_state,state,resource_plane_id,idempotency_key,request_hash,timeout_seconds,timeout_at,revision,created_at,updated_at,subprocess_type,subprocess_version)
			 VALUES ('run_pause','tenant_pause','agent','standard','untrusted','running','running','rp_pause','key_pause','hash_pause',600,$1,1,$2,$2,'speckit','1')`, []any{now.Add(10 * time.Minute), now}},
		{`INSERT INTO workload_run_attempts(id,tenant_id,workload_run_id,generation,attempt_number,resource_plane_id,idempotency_token,state,created_at,updated_at)
			 VALUES ('attempt_pause','tenant_pause','run_pause',1,1,'rp_pause','token_pause','running',$1,$1)`, []any{now}},
	} {
		if _, err := pool.Exec(ctx, query.sql, query.args...); err != nil {
			t.Fatal(err)
		}
	}
	var leaseRevision int64
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		var err error
		leaseRevision, err = ClaimCheckpointLease(ctx, tx, "tenant_pause", "run_pause", "attempt_pause", "owner_pause", 1, 1, now, time.Minute)
		return struct{}{}, err
	}); err != nil || leaseRevision != 2 {
		t.Fatalf("lease revision=%d err=%v", leaseRevision, err)
	}
	checkpointRef, _ := json.Marshal(map[string]string{"tenant_id": "tenant_pause", "run_id": "run_pause", "attempt_id": "attempt_pause",
		"generation": "generation-001", "manifest_sha256": strings.Repeat("a", 64)})
	snapshotRef, _ := json.Marshal(map[string]any{"tenant_id": "tenant_pause", "run_id": "run_pause", "attempt_id": "attempt_pause",
		"subprocess_type": "speckit", "generation": 1, "revision": 3, "sha256": strings.Repeat("b", 64)})
	input := PausedProcessAdoption{Checkpoint: CheckpointAdoption{TenantID: "tenant_pause", RunID: "run_pause", Revision: leaseRevision,
		AttemptID: "attempt_pause", Generation: 1, Reference: string(checkpointRef), LeaseOwner: "owner_pause", SubprocessType: "speckit",
		SubprocessVersion: "1", Now: now.Add(time.Second)}, SnapshotRevision: 3, SnapshotReference: string(snapshotRef)}
	if _, err := transaction.Within(ctx, pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (struct{}, error) {
		return struct{}{}, AdoptPausedProcess(ctx, tx, input)
	}); err != nil {
		t.Fatal(err)
	}
	var state, storedCheckpoint, storedSnapshot, adoptedAttempt string
	var checkpointGeneration, snapshotGeneration, snapshotRevision, runRevision int64
	var leaseOwner *string
	if err := pool.QueryRow(ctx, `SELECT state,checkpoint_ref,checkpoint_attempt_id,checkpoint_generation,subprocess_state_ref,
		subprocess_state_generation,subprocess_state_revision,checkpoint_lease_owner,revision FROM workload_runs WHERE id='run_pause'`).
		Scan(&state, &storedCheckpoint, &adoptedAttempt, &checkpointGeneration, &storedSnapshot, &snapshotGeneration, &snapshotRevision, &leaseOwner, &runRevision); err != nil {
		t.Fatal(err)
	}
	if state != string(domain.WorkloadWaitingApproval) || storedCheckpoint != string(checkpointRef) || storedSnapshot != string(snapshotRef) ||
		adoptedAttempt != "attempt_pause" || checkpointGeneration != 1 || snapshotGeneration != 1 || snapshotRevision != 3 || leaseOwner != nil || runRevision != 4 {
		t.Fatalf("paused adoption state=%s checkpoint=%q snapshot=%q attempt=%q generations=%d/%d snapshot_revision=%d lease=%v run_revision=%d",
			state, storedCheckpoint, storedSnapshot, adoptedAttempt, checkpointGeneration, snapshotGeneration, snapshotRevision, leaseOwner, runRevision)
	}
	var eventCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workload_run_events WHERE workload_run_id='run_pause' AND event_type='workload.waiting_approval'`).Scan(&eventCount); err != nil || eventCount != 1 {
		t.Fatalf("waiting approval event count=%d err=%v", eventCount, err)
	}
}
