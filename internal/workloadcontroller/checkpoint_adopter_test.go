package workloadcontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

type checkpointAdopterStore struct {
	ref   workloadagentcore.CheckpointRef
	calls int
}

func (s *checkpointAdopterStore) Save(_ context.Context, request workloadagentcore.SaveCheckpointRequest) (workloadagentcore.CheckpointRef, error) {
	s.calls++
	digest, _ := request.Manifest.SHA256()
	s.ref = workloadagentcore.CheckpointRef{TenantID: request.Manifest.TenantID, RunID: request.Manifest.RunID,
		AttemptID: request.Manifest.AttemptID, Generation: request.Manifest.Generation, ManifestSHA256: digest}
	return s.ref, nil
}

func (*checkpointAdopterStore) Restore(context.Context, workloadagentcore.CheckpointRef, string) error {
	return nil
}
func (*checkpointAdopterStore) Delete(context.Context, workloadagentcore.CheckpointRef) error {
	return nil
}

type checkpointAdopterBeginFailure struct{}

func (checkpointAdopterBeginFailure) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("database unavailable")
}

func TestCheckpointAdopterValidatesIdentityBeforeWriting(t *testing.T) {
	store := &checkpointAdopterStore{}
	adopter := &CheckpointAdopter{Pool: checkpointAdopterBeginFailure{}, Store: store}
	request := testCheckpointSaveRequest()
	adoption := workloads.CheckpointAdoption{TenantID: domain.TenantID("tenant_1"), RunID: domain.WorkloadRunID("run_1"),
		AttemptID: "other_attempt", Generation: 1, LeaseOwner: "owner", SubprocessType: "direct", SubprocessVersion: "1", Now: time.Now()}
	if _, err := adopter.SaveAndAdopt(context.Background(), request, adoption); !errors.Is(err, ErrCheckpointAdoption) {
		t.Fatalf("identity mismatch error = %v", err)
	}
	if store.calls != 0 {
		t.Fatalf("wrote checkpoint before validating its identity: calls=%d", store.calls)
	}
}

func TestCheckpointAdopterWritesBeforeDatabaseTransaction(t *testing.T) {
	store := &checkpointAdopterStore{}
	adopter := &CheckpointAdopter{Pool: checkpointAdopterBeginFailure{}, Store: store, Now: func() time.Time { return time.Unix(10, 0) }}
	request := testCheckpointSaveRequest()
	adoption := workloads.CheckpointAdoption{TenantID: domain.TenantID("tenant_1"), RunID: domain.WorkloadRunID("run_1"),
		AttemptID: "attempt_1", Generation: 1, LeaseOwner: "owner", SubprocessType: "direct", SubprocessVersion: "1"}
	if _, err := adopter.SaveAndAdopt(context.Background(), request, adoption); !errors.Is(err, ErrCheckpointAdoption) {
		t.Fatalf("database failure error = %v", err)
	}
	if store.calls != 1 {
		t.Fatalf("checkpoint save did not precede database transaction: calls=%d", store.calls)
	}
}

func testCheckpointSaveRequest() workloadagentcore.SaveCheckpointRequest {
	archive := []byte("checkpoint")
	digest := sha256.Sum256(archive)
	return workloadagentcore.SaveCheckpointRequest{Archive: archive, Manifest: workloadagentcore.CheckpointManifest{
		SchemaVersion: 2, TenantID: "tenant_1", RunID: "run_1", AttemptID: "attempt_1", Generation: "generation-001",
		Subprocess: workloadagentcore.SubprocessSpec{Type: "direct", Version: "1"},
		CommitSHA:  "0123456789abcdef0123456789abcdef01234567", SourceSHA256: strings.Repeat("a", 64), ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive)),
	}}
}

var _ transaction.Beginner = checkpointAdopterBeginFailure{}
