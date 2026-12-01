package workloadagentcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckpointManifestBindsVersionAndArchiveDigest(t *testing.T) {
	archive := []byte("checkpoint bytes")
	digest := sha256.Sum256(archive)
	manifest := CheckpointManifest{SchemaVersion: 2, TenantID: "tenant", RunID: "run", AttemptID: "attempt",
		Generation: "generation-1", Subprocess: SubprocessSpec{Type: "direct", Version: "1"},
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: strings.Repeat("a", 64), ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive))}
	first, err := manifest.SHA256()
	if err != nil || first == "" {
		t.Fatalf("manifest digest = %q, %v", first, err)
	}
	manifest.ArchiveBytes++
	second, err := manifest.SHA256()
	if err != nil || first == second {
		t.Fatalf("manifest mutation was not reflected in digest: %q %q %v", first, second, err)
	}
	manifest.Subprocess.Type = "unknown"
	if _, err := manifest.JSON(); err == nil {
		t.Fatal("accepted unknown subprocess")
	}
}

func TestCheckpointManifestRejectsUnknownSubprocessVersionAndInvalidConfig(t *testing.T) {
	archive := []byte("checkpoint bytes")
	digest := sha256.Sum256(archive)
	base := CheckpointManifest{SchemaVersion: 2, TenantID: "tenant", RunID: "run", AttemptID: "attempt",
		Generation: "generation-1", Subprocess: SubprocessSpec{Type: "speckit", Version: "1"},
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", SourceSHA256: strings.Repeat("a", 64), ArchiveSHA256: hex.EncodeToString(digest[:]), ArchiveBytes: int64(len(archive))}
	for name, mutate := range map[string]func(*CheckpointManifest){
		"unknown version":   func(manifest *CheckpointManifest) { manifest.Subprocess.Version = "2" },
		"non-object config": func(manifest *CheckpointManifest) { manifest.Subprocess.Config = json.RawMessage(`[]`) },
		"invalid config":    func(manifest *CheckpointManifest) { manifest.Subprocess.Config = json.RawMessage(`{"x":`) },
		"oversized config": func(manifest *CheckpointManifest) {
			manifest.Subprocess.Config = json.RawMessage(`{"x":"` + strings.Repeat("x", maxCheckpointSubprocessConfigBytes) + `"}`)
		},
		"invalid commit":        func(manifest *CheckpointManifest) { manifest.CommitSHA = strings.Repeat("g", 40) },
		"invalid source digest": func(manifest *CheckpointManifest) { manifest.SourceSHA256 = "invalid" },
		"old schema version":    func(manifest *CheckpointManifest) { manifest.SchemaVersion = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			manifest := base
			mutate(&manifest)
			if _, err := manifest.JSON(); err == nil {
				t.Fatal("accepted invalid checkpoint manifest")
			}
		})
	}
}

func TestCheckpointRefJSONIsStrictAndBounded(t *testing.T) {
	ref := CheckpointRef{TenantID: "tenant-1", RunID: "run-1", AttemptID: "attempt-1", Generation: "generation-001",
		ManifestSHA256: strings.Repeat("a", 64)}
	encoded, err := ref.JSON()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeCheckpointRef(encoded)
	if err != nil || decoded != ref {
		t.Fatalf("checkpoint reference round trip = %+v, %v", decoded, err)
	}
	for _, malformed := range [][]byte{
		append(append([]byte(nil), encoded...), []byte(` {}`)...),
		[]byte(`{"tenant_id":"tenant-1","run_id":"run-1","attempt_id":"attempt-1","generation":"generation-001","manifest_sha256":"` + strings.Repeat("a", 64) + `","extra":true}`),
		[]byte(strings.Repeat("x", 4097)),
	} {
		if _, err := DecodeCheckpointRef(malformed); err == nil {
			t.Fatal("accepted malformed checkpoint reference")
		}
	}
}
