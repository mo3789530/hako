package workloadagentcore

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilesystemCheckpointStoreSavesRestoresAndRejectsTampering(t *testing.T) {
	workflowState := []byte(`{"run_id":"speckit_run_1","status":"paused","current_step_id":"review-spec"}`)
	var archiveBuffer bytes.Buffer
	archiveWriter := tar.NewWriter(&archiveBuffer)
	if err := archiveWriter.WriteHeader(&tar.Header{Name: ".specify/workflows/runs/speckit_run_1/state.json", Mode: 0600, Size: int64(len(workflowState)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := archiveWriter.Write(workflowState); err != nil {
		t.Fatal(err)
	}
	if err := archiveWriter.Close(); err != nil {
		t.Fatal(err)
	}
	archive := archiveBuffer.Bytes()
	digest := sha256.Sum256(archive)
	manifest := CheckpointManifest{SchemaVersion: 2, TenantID: "tenant_1", RunID: "run_1", AttemptID: "attempt_1",
		Generation: "generation_1", Subprocess: SubprocessSpec{Type: "speckit", Version: "1"},
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: strings.Repeat("a", 64), ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive))}
	store := FilesystemCheckpointStore{Root: t.TempDir()}
	ref, err := store.Save(context.Background(), SaveCheckpointRequest{Manifest: manifest, Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	loadedManifest, err := store.ReadManifest(context.Background(), ref)
	loadedManifestDigest, loadedManifestErr := loadedManifest.SHA256()
	wantManifestDigest, wantManifestErr := manifest.SHA256()
	if err != nil || loadedManifestErr != nil || wantManifestErr != nil || loadedManifestDigest != wantManifestDigest {
		t.Fatalf("read checkpoint manifest = %+v, %v", loadedManifest, err)
	}
	destination := filepath.Join(t.TempDir(), "restored.tar.zst")
	if err := store.Restore(context.Background(), ref, destination); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(destination)
	if err != nil || string(restored) != string(archive) {
		t.Fatalf("restored archive = %q, %v", restored, err)
	}
	tarReader := tar.NewReader(bytes.NewReader(restored))
	entry, err := tarReader.Next()
	if err != nil || entry.Name != ".specify/workflows/runs/speckit_run_1/state.json" {
		t.Fatalf("restored Spec Kit state entry = %+v, %v", entry, err)
	}
	restoredWorkflowState, err := io.ReadAll(tarReader)
	if err != nil || !bytes.Equal(restoredWorkflowState, workflowState) {
		t.Fatalf("restored Spec Kit workflow state = %q, %v", restoredWorkflowState, err)
	}
	archivePath := filepath.Join(store.Root, ref.TenantID, "runs", ref.RunID, "checkpoints", ref.AttemptID, ref.Generation, ref.ManifestSHA256, "checkpoint.tar.zst")
	if err := os.WriteFile(archivePath, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Restore(context.Background(), ref, filepath.Join(t.TempDir(), "tampered.tar.zst")); err == nil {
		t.Fatal("restored a checkpoint with a changed archive")
	}
}
