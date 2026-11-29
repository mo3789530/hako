package workloadagentcore

import (
	"context"
	"testing"
)

func TestSubprocessRegistryDefaultsToDirectAndRejectsUnknown(t *testing.T) {
	registry, err := NewSubprocessRegistry(DirectSubprocess{})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := registry.Resolve(SubprocessSpec{})
	if err != nil || resolved.Name() != "direct" {
		t.Fatalf("default subprocess = %v, %v", resolved, err)
	}
	if _, err := registry.Resolve(SubprocessSpec{Type: "speckit"}); err == nil {
		t.Fatal("resolved an unregistered subprocess")
	}
}

func TestDirectSubprocessRequiresTrustedRunIdentity(t *testing.T) {
	_, err := (DirectSubprocess{}).Start(context.Background(), ProcessRequest{RunID: "run", TenantID: "tenant", AttemptID: "attempt", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (DirectSubprocess{}).Start(context.Background(), ProcessRequest{}); err == nil {
		t.Fatal("accepted empty process request")
	}
}
