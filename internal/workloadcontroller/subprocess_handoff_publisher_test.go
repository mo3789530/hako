package workloadcontroller

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/workloadagentcore"
)

type handoffRoundTripper func(*http.Request) (*http.Response, error)

func (f handoffRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestControlPlaneHandoffPublisherSendsSignedMetadataWithoutArchive(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	now := time.Unix(100, 0).UTC()
	requestCount := 0
	transport := handoffRoundTripper(func(request *http.Request) (*http.Response, error) {
		requestCount++
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		if request.Method != http.MethodPost || request.URL.Path != "/v1/internal/resource-planes/rp_1/workload-subprocess-handoffs" ||
			request.Header.Get("Content-Type") != "application/json" || request.Header.Get("X-Hako-Signature") !=
			subprocessHandoffSignature(key, request.Method, request.URL.EscapedPath(), request.Header.Get("X-Hako-Timestamp"),
				request.Header.Get("X-Hako-Report-ID"), body) || strings.Contains(string(body), "checkpoint archive") {
			t.Fatalf("handoff request is invalid or contains archive bytes: headers=%v body=%s", request.Header, body)
		}
		return &http.Response{StatusCode: http.StatusAccepted, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(
			`{"accepted":true,"state":"waiting_approval","revision":8}`))}, nil
	})
	publisher, err := NewControlPlaneSubprocessHandoffPublisher(SubprocessHandoffPublisherConfig{Endpoint: "https://control.example",
		ResourcePlaneID: "rp_1", HMACKey: key, Transport: transport, Now: func() time.Time { return now }, Random: strings.NewReader(strings.Repeat("n", 16))})
	if err != nil {
		t.Fatal(err)
	}
	request, result := pausedSubprocessResultFixture()
	handoff := SubprocessHandoff{Attempt: workloadagentcore.SubprocessInvocationPinsFromRequest(request), Snapshot: result.Snapshot}
	command := request.Command
	if err := publisher.Publish(context.Background(), command, handoff); err != nil {
		t.Fatalf("publish handoff: %v", err)
	}
	if requestCount != 1 {
		t.Fatalf("publisher called transport %d times", requestCount)
	}
	command.AttemptID = "stale_attempt"
	if err := publisher.Publish(context.Background(), command, handoff); err == nil || requestCount != 1 {
		t.Fatalf("publisher sent a foreign attempt: calls=%d err=%v", requestCount, err)
	}
}
