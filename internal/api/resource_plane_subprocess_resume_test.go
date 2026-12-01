package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

func TestSubprocessResumeRouteIsRegisteredOnlyWithBrokerDependencies(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	resolveKey := func(_ context.Context, _ domain.ResourcePlaneID) ([]byte, error) { return key, nil }
	checkpoints := workloadagentcore.FilesystemCheckpointStore{Root: t.TempDir()}
	snapshots := workloadagentcore.NewMemorySubprocessSnapshotStore()

	withBroker := NewHandler(nil, nil, WorkspaceCreateConfig{ResourcePlaneSubprocessHandoffKeyResolver: resolveKey,
		SubprocessCheckpoints: checkpoints, SubprocessSnapshots: snapshots})
	request := httptest.NewRequest(http.MethodPost, "/v1/internal/resource-planes/rp_123/workload-subprocess-resumes", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	withBroker.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "invalid Resource Plane credentials") {
		t.Fatalf("resume broker route did not reach its handler: status=%d body=%s", response.Code, response.Body.String())
	}

	withoutBroker := NewHandler(nil, nil)
	request = httptest.NewRequest(http.MethodPost, "/v1/internal/resource-planes/rp_123/workload-subprocess-resumes", strings.NewReader(`{}`))
	response = httptest.NewRecorder()
	withoutBroker.ServeHTTP(response, request)
	if strings.Contains(response.Body.String(), "invalid Resource Plane credentials") {
		t.Fatal("resume route was registered without broker dependencies")
	}
}
