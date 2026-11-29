package workloadagentcore

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestFilesystemSubprocessSnapshotStoreUsesImmutableAttemptBoundObjects(t *testing.T) {
	ctx := context.Background()
	store := FilesystemSubprocessSnapshotStore{Root: t.TempDir()}
	snapshot := validSubprocessSnapshot()
	ref, err := store.Save(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(ctx, ref)
	if err != nil || loaded.Revision != snapshot.Revision || loaded.RunID != snapshot.RunID {
		t.Fatalf("load snapshot = %+v, %v", loaded, err)
	}
	if duplicate, err := store.Save(ctx, snapshot); err != nil || duplicate != ref {
		t.Fatalf("immutable idempotent save = %+v, %v", duplicate, err)
	}

	objectPath, err := store.objectPath(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(objectPath, []byte(`{"tampered":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(ctx, ref); err == nil {
		t.Fatal("loaded a modified snapshot")
	}
	if err := store.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(ctx, ref); err == nil {
		t.Fatal("loaded a deleted snapshot")
	}
}

func TestMemorySubprocessSnapshotStoreCopiesBytesAndFencesIdentity(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySubprocessSnapshotStore()
	snapshot := validSubprocessSnapshot()
	ref, err := store.Save(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(ctx, ref)
	if err != nil || loaded.State != ProcessRunning {
		t.Fatalf("load snapshot = %+v, %v", loaded, err)
	}
	foreign := ref
	foreign.TenantID = "tenant-foreign"
	if _, err := store.Load(ctx, foreign); err == nil {
		t.Fatal("loaded a snapshot through a foreign Tenant reference")
	}
	if err := store.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(ctx, ref); err == nil {
		t.Fatal("loaded a deleted snapshot")
	}
}

type subprocessSnapshotS3 struct {
	mu              sync.Mutex
	objects         map[string][]byte
	lastIfNoneMatch string
	lastEncryption  string
	lastKMSKey      string
}

func (s *subprocessSnapshotS3) PutObject(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := aws.ToString(input.Key)
	s.lastIfNoneMatch = aws.ToString(input.IfNoneMatch)
	s.lastEncryption = string(input.ServerSideEncryption)
	s.lastKMSKey = aws.ToString(input.SSEKMSKeyId)
	if s.lastIfNoneMatch != "*" {
		return nil, io.ErrUnexpectedEOF
	}
	if input.IfNoneMatch != nil && aws.ToString(input.IfNoneMatch) == "*" && s.objects[key] != nil {
		return nil, io.ErrClosedPipe
	}
	data, err := io.ReadAll(input.Body)
	if err != nil {
		return nil, err
	}
	s.objects[key] = data
	return &s3.PutObjectOutput{}, nil
}

func (s *subprocessSnapshotS3) GetObject(_ context.Context, input *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data := s.objects[aws.ToString(input.Key)]
	if data == nil {
		return nil, os.ErrNotExist
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(append([]byte(nil), data...)))}, nil
}

func (s *subprocessSnapshotS3) DeleteObject(_ context.Context, input *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, aws.ToString(input.Key))
	return &s3.DeleteObjectOutput{}, nil
}

func TestS3SubprocessSnapshotStoreUsesConditionalCreateAndKMS(t *testing.T) {
	ctx := context.Background()
	client := &subprocessSnapshotS3{objects: make(map[string][]byte)}
	store, err := NewS3SubprocessSnapshotStore(client, "hako-state-bucket", "tenants", "arn:aws:kms:ap-northeast-1:123456789012:key/12345678-1234-1234-1234-123456789012")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := validSubprocessSnapshot()
	ref, err := store.Save(ctx, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.objectKey(ref)
	if err != nil || !strings.HasPrefix(key, "tenants/tenant-1/runs/run-1/subprocess/speckit/state/attempt-1/") {
		t.Fatalf("snapshot object key = %q, %v", key, err)
	}
	if client.lastIfNoneMatch != "*" || client.lastEncryption != "aws:kms" || client.lastKMSKey == "" {
		t.Fatalf("S3 snapshot write omitted conditional creation or KMS encryption: if-none=%q encryption=%q kms=%q",
			client.lastIfNoneMatch, client.lastEncryption, client.lastKMSKey)
	}
	if duplicate, err := store.Save(ctx, snapshot); err != nil || duplicate != ref {
		t.Fatalf("idempotent conditional save = %+v, %v", duplicate, err)
	}
	loaded, err := store.Load(ctx, ref)
	if err != nil || loaded.AttemptID != snapshot.AttemptID {
		t.Fatalf("load S3 snapshot = %+v, %v", loaded, err)
	}
	client.mu.Lock()
	client.objects[key] = []byte(`{"tampered":true}`)
	client.mu.Unlock()
	if _, err := store.Load(ctx, ref); err == nil {
		t.Fatal("loaded a modified S3 snapshot")
	}
	mutated := snapshot
	mutated.State = ProcessDone
	if changed, err := store.Save(ctx, mutated); err != nil || changed.SHA256 == ref.SHA256 {
		t.Fatalf("changed immutable snapshot = %+v, %v", changed, err)
	}
	if err := store.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
}

func TestSubprocessSnapshotStoreRejectsForeignOrMalformedRefs(t *testing.T) {
	ctx := context.Background()
	store := FilesystemSubprocessSnapshotStore{Root: t.TempDir()}
	ref, err := store.Save(ctx, validSubprocessSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []SubprocessSnapshotRef{
		{TenantID: "../tenant", RunID: ref.RunID, AttemptID: ref.AttemptID, Generation: ref.Generation, Revision: ref.Revision, SHA256: ref.SHA256},
		{TenantID: ref.TenantID, RunID: ref.RunID, AttemptID: ref.AttemptID, Generation: 0, Revision: ref.Revision, SHA256: ref.SHA256},
	} {
		if _, err := store.Load(ctx, invalid); err == nil {
			t.Fatal("loaded a snapshot through an invalid reference")
		}
	}
	if _, err := os.Stat(filepath.Join(store.Root, "tenant-1", "runs", "run-1")); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(filepath.Join(store.Root, "tenant-1", "runs", "run-1", "subprocess", "speckit", "state", "attempt-1",
		"generation-002", "revision-000003", ref.SHA256+".json"))
	if err != nil || !bytes.Contains(encoded, []byte(`"state":"running"`)) {
		t.Fatalf("snapshot object missing expected process state: %s %v", encoded, err)
	}
}
