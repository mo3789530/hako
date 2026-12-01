package workloadjournal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestJournalFreezesSpecificationAndResult(t *testing.T) {
	j, err := New(Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_1", Generation: 1, ResourcePlaneID: "rp_1", IdempotencyToken: "token_1"}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	j.ExecutionState = Succeeded
	j.CleanupState = CleanupPending
	j.SpecificationHash = strings.Repeat("a", 64)
	j.ResultPayload = json.RawMessage(`{"schema_version":1,"tenant_id":"tenant_1","workload_run_id":"run_1","attempt_id":"attempt_1","generation":1,"resource_plane_id":"rp_1","status":"succeeded"}`)
	if err := j.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"specification", "result", "publication"} {
		t.Run(field, func(t *testing.T) {
			old := j
			old.ResultPublished = true
			next := old
			next.Revision++
			switch field {
			case "specification":
				next.SpecificationHash = strings.Repeat("b", 64)
			case "result":
				next.ResultPayload = append([]byte{' '}, j.ResultPayload...)
			case "publication":
				next.ResultPublished = false
			}
			if err := ValidateUpdate(Snapshot{Journal: old, ETag: "etag"}, next); !errors.Is(err, ErrConflict) {
				t.Fatal("durable metadata mutated", err)
			}
		})
	}
	for _, field := range []string{"hash", "missing_payload", "wrong_tenant", "nonterminal", "oversized"} {
		t.Run(field, func(t *testing.T) {
			next := j
			switch field {
			case "hash":
				next.SpecificationHash = "bad"
			case "missing_payload":
				next.ResultPublished = true
				next.ResultPayload = nil
			case "wrong_tenant":
				next.ResultPayload = json.RawMessage(strings.ReplaceAll(string(j.ResultPayload), "tenant_1", "tenant_other"))
			case "nonterminal":
				next.ExecutionState = Running
				next.CleanupState = CleanupNotStarted
			case "oversized":
				next.ResultPayload = make([]byte, 32769)
			}
			if err := next.Validate(); err == nil {
				t.Fatal("invalid journal result accepted")
			}
		})
	}
}

func TestJournalRejectsResultPublicationBeforeCleanupConfirmation(t *testing.T) {
	j, err := New(Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_1", Generation: 1, ResourcePlaneID: "rp_1", IdempotencyToken: "token_1"}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	j.ExecutionState = Succeeded
	j.CleanupState = CleanupPending
	j.ResultPayload = json.RawMessage(`{"schema_version":1,"tenant_id":"tenant_1","workload_run_id":"run_1","attempt_id":"attempt_1","generation":1,"resource_plane_id":"rp_1","status":"succeeded"}`)
	if err := j.Validate(); err != nil {
		t.Fatalf("durable result should be allowed while cleanup is pending: %v", err)
	}
	j.ResultPublished = true
	if err := j.Validate(); err == nil {
		t.Fatal("result publication before cleanup confirmation was accepted")
	}
	j.CleanupState = CleanupConfirmed
	if err := j.Validate(); err != nil {
		t.Fatalf("publication after cleanup confirmation rejected: %v", err)
	}
}

func TestJournalFencesAndRecoversPausedSubprocessHandoff(t *testing.T) {
	now := time.Now().UTC()
	j, err := New(Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_1", Generation: 1,
		ResourcePlaneID: "rp_1", IdempotencyToken: "token_1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	j.ExecutionState = Running
	previous := Snapshot{Journal: j, ETag: "etag-running"}
	pending := j
	pending.ExecutionState = HandoffPending
	pending.SubprocessHandoffRef = json.RawMessage(`{"checkpoint_ref":{},"snapshot_ref":{}}`)
	pending.Revision++
	pending.UpdatedAt = now.Add(time.Second)
	if err := ValidateUpdate(previous, pending); err != nil {
		t.Fatalf("persist pending handoff: %v", err)
	}
	if !recoverable(pending) {
		t.Fatal("pending handoff was not scheduled for retry")
	}
	waiting := pending
	waiting.ExecutionState = WaitingApproval
	waiting.CleanupState = CleanupPending
	waiting.Revision++
	waiting.UpdatedAt = now.Add(2 * time.Second)
	if err := ValidateUpdate(Snapshot{Journal: pending, ETag: "etag-pending"}, waiting); err != nil {
		t.Fatalf("record adopted handoff: %v", err)
	}
	cleaned := waiting
	cleaned.CleanupState = CleanupConfirmed
	cleaned.Revision++
	cleaned.UpdatedAt = now.Add(3 * time.Second)
	if err := ValidateUpdate(Snapshot{Journal: waiting, ETag: "etag-waiting"}, cleaned); err != nil {
		t.Fatalf("confirm Runtime cleanup: %v", err)
	}
	beforePublished := cleaned
	cleaned.HandoffPublished = true
	cleaned.Revision++
	cleaned.UpdatedAt = now.Add(4 * time.Second)
	if err := ValidateUpdate(Snapshot{Journal: beforePublished, ETag: "etag-cleaned"}, cleaned); err != nil {
		t.Fatalf("acknowledge durable handoff: %v", err)
	}
	if recoverable(cleaned) {
		t.Fatal("completed handoff remained in the recovery sweep")
	}
	mutated := cleaned
	mutated.SubprocessHandoffRef = json.RawMessage(`{"different":true}`)
	mutated.Revision++
	mutated.UpdatedAt = now.Add(5 * time.Second)
	if err := ValidateUpdate(Snapshot{Journal: cleaned, ETag: "etag-published"}, mutated); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted mutation of the durable handoff reference")
	}
}

func TestFrozenSpecificationHashAndImmutability(t *testing.T) {
	j, err := New(Command{TenantID: "tenant_1", WorkloadRunID: "run_1", AttemptID: "attempt_1", Generation: 1, ResourcePlaneID: "rp_1", IdempotencyToken: "token_1"}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	j.SpecificationPayload = json.RawMessage(`{"source_digest":"fixed"}`)
	digest := sha256.Sum256(j.SpecificationPayload)
	j.SpecificationHash = hex.EncodeToString(digest[:])
	data, err := Encode(j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(data); err != nil {
		t.Fatal("frozen payload lost on round trip", err)
	}
	next := j
	next.SpecificationPayload = json.RawMessage(`{"source_digest":"changed"}`)
	next.Revision++
	if err := next.Validate(); err == nil {
		t.Fatal("modified payload accepted with old hash")
	}
	digest = sha256.Sum256(next.SpecificationPayload)
	next.SpecificationHash = hex.EncodeToString(digest[:])
	if err := ValidateUpdate(Snapshot{Journal: j, ETag: "etag"}, next); !errors.Is(err, ErrConflict) {
		t.Fatal("rewrote frozen payload and hash", err)
	}
}
