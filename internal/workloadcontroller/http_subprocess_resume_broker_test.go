package workloadcontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

func TestHTTPSubprocessResumeBrokerSignsLookupAndDecodesMaterial(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.EscapedPath() != "/v1/internal/resource-planes/rp_123/workload-subprocess-resumes" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.EscapedPath())
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		timestamp, reportID := r.Header.Get("X-Hako-Timestamp"), r.Header.Get("X-Hako-Report-ID")
		if got, want := r.Header.Get("X-Hako-Signature"), subprocessHandoffSignature(key, r.Method, r.URL.EscapedPath(), timestamp, reportID, body); got != want {
			t.Errorf("signature = %q, want %q", got, want)
		}
		var lookup SubprocessResumeLookupRequest
		if err := json.Unmarshal(body, &lookup); err != nil {
			t.Fatal(err)
		}
		if lookup.SchemaVersion != 1 || lookup.ResourcePlaneID != "rp_123" || lookup.Generation != 2 || lookup.RunID != "run_123" || lookup.Subprocess.Type != "speckit" {
			t.Errorf("unexpected lookup: %+v", lookup)
		}
		archive := []byte("checkpoint")
		sum := sha256.Sum256(archive)
		material := SubprocessResumeMaterial{Decision: "approve", Archive: archive,
			Snapshot: workloadagentcore.SubprocessSnapshot{TenantID: "tenant_123", RunID: "run_123", Subprocess: workloadagentcore.SubprocessStateSpec{Type: "speckit"}}}
		material.Snapshot.TenantID = lookup.TenantID
		material.Snapshot.Subprocess.Version = lookup.Subprocess.Version
		material.Manifest.ArchiveSHA256 = hex.EncodeToString(sum[:])
		_ = json.NewEncoder(w).Encode(SubprocessResumeLookupResponse{SchemaVersion: 1, Material: material})
	}))
	defer server.Close()

	broker, err := NewHTTPSubprocessResumeBroker(HTTPSubprocessResumeBrokerConfig{Endpoint: server.URL, ResourcePlaneID: "rp_123", HMACKey: key,
		Transport: server.Client().Transport, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }, Random: strings.NewReader(strings.Repeat("n", 16))})
	if err != nil {
		t.Fatal(err)
	}
	base := workloadagentcore.SubprocessInvocationRequest{Mode: workloadagentcore.SubprocessInvocationStart,
		Command: workloadjournal.Command{TenantID: "tenant_123", WorkloadRunID: "run_123", AttemptID: "attempt_002", Generation: 2,
			ResourcePlaneID: "rp_123", IdempotencyToken: "idem_123"},
		Subprocess: workloadagentcore.SubprocessSpec{Type: "speckit", Version: "1"}, CommitSHA: strings.Repeat("a", 40),
		SourceSHA256: strings.Repeat("b", 64)}
	material, err := broker.ResolveApprovedSubprocessResume(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if material.Decision != "approve" || string(material.Archive) != "checkpoint" || material.Snapshot.RunID != "run_123" {
		t.Fatalf("unexpected resume material: %+v", material)
	}
}

func TestNewHTTPSubprocessResumeBrokerRejectsNonHTTPS(t *testing.T) {
	_, err := NewHTTPSubprocessResumeBroker(HTTPSubprocessResumeBrokerConfig{Endpoint: "http://control.example", ResourcePlaneID: domain.ResourcePlaneID("rp_123"), HMACKey: []byte(strings.Repeat("k", 32))})
	if err == nil {
		t.Fatal("expected plain HTTP endpoint to be rejected")
	}
}
