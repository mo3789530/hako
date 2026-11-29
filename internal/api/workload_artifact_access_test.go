package api

import "testing"

func TestWorkloadArtifactGatewayURLUsesOnlyConfiguredHTTPSOrigin(t *testing.T) {
	got, err := workloadArtifactGatewayURL("https://artifact-rp.example.test", "artifact_1")
	if err != nil || got != "https://artifact-rp.example.test/v1/workload-artifacts/artifact_1" {
		t.Fatalf("Gateway URL = %q, %v", got, err)
	}
	for _, tc := range []struct{ origin, artifact string }{
		{"http://artifact-rp.example.test", "artifact_1"},
		{"https://user@artifact-rp.example.test", "artifact_1"},
		{"https://artifact-rp.example.test/path", "artifact_1"},
		{"https://artifact-rp.example.test?ticket=x", "artifact_1"},
		{"https://artifact-rp.example.test#fragment", "artifact_1"},
		{"https://artifact-rp.example.test", "../other"},
	} {
		if got, err := workloadArtifactGatewayURL(tc.origin, tc.artifact); err == nil {
			t.Errorf("accepted origin=%q artifact=%q as %q", tc.origin, tc.artifact, got)
		}
	}
}
