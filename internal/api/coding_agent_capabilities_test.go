package api

import "testing"

func TestRunnableCodingAgentCapabilitiesFailsClosedUntilAllGatesAreEnabled(t *testing.T) {
	tests := []struct {
		name           string
		config         WorkspaceCreateConfig
		factoryEnabled bool
		modelEnabled   bool
		credential     bool
		github         bool
		wantReason     string
	}{
		{name: "generic workload runs disabled", config: WorkspaceCreateConfig{CodingAgentRunsEnabled: true}, factoryEnabled: true, modelEnabled: true, credential: true, wantReason: "agent_runs_disabled"},
		{name: "coding agent runs disabled", config: WorkspaceCreateConfig{WorkloadRunsEnabled: true}, factoryEnabled: true, modelEnabled: true, credential: true, wantReason: "agent_runs_disabled"},
		{name: "repository factory disabled", config: WorkspaceCreateConfig{WorkloadRunsEnabled: true, CodingAgentRunsEnabled: true}, modelEnabled: true, credential: true, wantReason: "repository_factory_disabled"},
		{name: "repository model access disabled", config: WorkspaceCreateConfig{WorkloadRunsEnabled: true, CodingAgentRunsEnabled: true}, factoryEnabled: true, credential: true, wantReason: "agent_model_access_unavailable"},
		{name: "model credential unavailable", config: WorkspaceCreateConfig{WorkloadRunsEnabled: true, CodingAgentRunsEnabled: true}, factoryEnabled: true, modelEnabled: true, wantReason: "agent_model_access_unavailable"},
		{name: "tenant GitHub integration unavailable", config: WorkspaceCreateConfig{WorkloadRunsEnabled: true, CodingAgentRunsEnabled: true}, factoryEnabled: true, modelEnabled: true, credential: true, wantReason: "github_integration_unavailable"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := runnableCodingAgentCapabilities(test.config, test.factoryEnabled, test.modelEnabled, test.credential, test.github)
			if got.Enabled || got.Reason != test.wantReason || len(got.SupportedCombinations) != 0 || got.Defaults != nil {
				t.Fatalf("disabled capabilities = %+v", got)
			}
		})
	}
}

func TestRunnableCodingAgentCapabilitiesAdvertisesOnlyImplementedCombination(t *testing.T) {
	got := runnableCodingAgentCapabilities(WorkspaceCreateConfig{WorkloadRunsEnabled: true, CodingAgentRunsEnabled: true}, true, true, true, true)
	want := codingAgentCombination{Runtime: "agentcore", Agent: "hako-coding-agent", Subprocess: "direct"}
	if !got.Enabled || got.Reason != "" || len(got.SupportedCombinations) != 1 || got.Defaults == nil || *got.Defaults != want || got.SupportedCombinations[0] != want {
		t.Fatalf("runnable capabilities = %+v, want only %+v", got, want)
	}
}
