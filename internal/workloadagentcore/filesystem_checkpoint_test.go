package workloadagentcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestFilesystemCheckpointStoreSavesRestoresAndRejectsTampering(t *testing.T) {
	archive := []byte("packed checkpoint")
	digest := sha256.Sum256(archive)
	manifest := CheckpointManifest{SchemaVersion: 1, TenantID: "tenant_1", RunID: "run_1", AttemptID: "attempt_1",
		Generation: "generation_1", Subprocess: SubprocessSpec{Type: "direct", Version: "1"},
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive))}
	store := FilesystemCheckpointStore{Root: t.TempDir()}
	ref, err := store.Save(context.Background(), SaveCheckpointRequest{Manifest: manifest, Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "restored.tar.zst")
	if err := store.Restore(context.Background(), ref, destination); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(destination)
	if err != nil || string(restored) != string(archive) {
		t.Fatalf("restored archive = %q, %v", restored, err)
	}
	archivePath := filepath.Join(store.Root, ref.TenantID, "runs", ref.RunID, "checkpoints", ref.AttemptID, ref.Generation, ref.ManifestSHA256, "checkpoint.tar.zst")
	if err := os.WriteFile(archivePath, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Restore(context.Background(), ref, filepath.Join(t.TempDir(), "tampered.tar.zst")); err == nil {
		t.Fatal("restored a checkpoint with a changed archive")
	}
}
