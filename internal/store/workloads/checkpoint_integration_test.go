//go:build integration

package workloads

import (
	"context"
	"errors"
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
		{`INSERT INTO workload_runs(id,tenant_id,kind,runtime_class,trust_level,desired_state,state,resource_plane_id,idempotency_key,request_hash,timeout_seconds,timeout_at,revision,created_at,updated_at)
		 VALUES ('run_ckpt','tenant_ckpt','agent','standard','untrusted','running','running','rp_ckpt','key_ckpt','hash_ckpt',600,$1,1,$2,$2)`, []any{now.Add(10 * time.Minute), now}},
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
		Generation: 1, Reference: "s3://bucket/ref", LeaseOwner: "owner_ckpt", SubprocessType: "direct", SubprocessVersion: "1", Now: now.Add(time.Second)}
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
}
