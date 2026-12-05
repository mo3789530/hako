package workloadagentcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type checkpointObjects map[string][]byte

func (o checkpointObjects) PutObject(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	body, err := io.ReadAll(input.Body)
	if err == nil {
		o[*input.Key] = body
	}
	return &s3.PutObjectOutput{}, err
}

func (o checkpointObjects) GetObject(_ context.Context, input *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	body, ok := o[*input.Key]
	if !ok {
		return nil, io.EOF
	}
	return &s3.GetObjectOutput{Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func (o checkpointObjects) DeleteObject(_ context.Context, input *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	delete(o, *input.Key)
	return &s3.DeleteObjectOutput{}, nil
}

func TestS3CheckpointStoreRoundTripAndDelete(t *testing.T) {
	archive := []byte("s3 checkpoint")
	hash := sha256.Sum256(archive)
	manifest := CheckpointManifest{SchemaVersion: 2, TenantID: "tenant_1", RunID: "run_1", AttemptID: "attempt_1", Generation: "gen_1",
		Subprocess: SubprocessSpec{Type: "direct"}, CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: strings.Repeat("a", 64),
		ArchiveSHA256: hex.EncodeToString(hash[:]), ArchiveBytes: int64(len(archive))}
	objects := checkpointObjects{}
	store, err := NewS3CheckpointStore(objects, "hako-checkpoints", "root", "")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := store.Save(context.Background(), SaveCheckpointRequest{Manifest: manifest, Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	loadedManifest, err := store.ReadManifest(context.Background(), ref)
	if err != nil || loadedManifest.TenantID != manifest.TenantID || loadedManifest.RunID != manifest.RunID ||
		loadedManifest.ArchiveSHA256 != manifest.ArchiveSHA256 || loadedManifest.SourceSHA256 != manifest.SourceSHA256 {
		t.Fatalf("read checkpoint manifest = %+v, %v", loadedManifest, err)
	}
	destination := t.TempDir() + "/restore.tar.zst"
	if err := store.Restore(context.Background(), ref, destination); err != nil {
		t.Fatal(err)
	}
	archiveKey := "root/tenant_1/runs/run_1/checkpoints/attempt_1/gen_1/" + ref.ManifestSHA256 + "/checkpoint.tar.zst"
	objects[archiveKey] = []byte("tampered")
	if err := store.Restore(context.Background(), ref, t.TempDir()+"/tampered.tar.zst"); err == nil {
		t.Fatal("restored an S3 checkpoint after archive tampering")
	}
	if err := store.Delete(context.Background(), ref); err != nil || len(objects) != 0 {
		t.Fatalf("delete left %d objects: %v", len(objects), err)
	}
}
