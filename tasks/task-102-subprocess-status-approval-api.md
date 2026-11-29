# Task 102 — Subprocess Status and Approval API

Status: Blocked. Parent: Task 100 items 7–10 and Task 101 FE-07.
Priority: P1. Snapshot contract, immutable stores, and DSQL fenced adoption
are implemented locally. Remaining work requires the Task 100 Runtime producer,
checkpoint handoff, and resume contract; no independent API/UI slice can safely
publish or authorize subprocess state before that producer exists.

Snapshot contract and immutable storage are locally implemented and verified
with `go test ./...` (2026-11-29). API publication/read, approval decisions,
and UI remain blocked on the Task 100 Runtime adapter contract.

## Goal

Expose validated Subprocess progress and human approval through the authenticated
Web Console without moving Spec Kit workflow internals into DSQL or exposing S3
references. Preserve Direct as the default and fail closed until an adapter
publishes a supported state snapshot.

## Implementation tasks

1. [x] Define a versioned, attempt-bound Subprocess snapshot contract
   with a safe public projection. Reject unknown states, invalid artifact
   metadata, raw storage references, invalid approvals, stale revisions, and
   unbounded fields. Add Go unit tests. Implemented in
   `internal/workloadagentcore/subprocess_state.go`; `go test
   ./internal/workloadagentcore` passes (2026-11-29).
2. [x] Implement S3 and filesystem snapshot stores with immutable revisions and
   conditional object creation; add memory store for tests. Scope every key to
   Tenant/Run/attempt and verify the snapshot digest on read. DSQL remains the
   authority for adopting the latest reference with Run/attempt fencing. Added
   fake-tested stores and tamper/identity checks in
   `internal/workloadagentcore/subprocess_snapshot_store.go` (2026-11-29).
3. [partial] Persist the active snapshot reference/revision in DSQL with
   Run/attempt fencing and a transactional outbox event. Added migration
   `000196_workload_subprocess_state_ref.sql`, internal Workload Run fields, and
   `AdoptSubprocessSnapshot` (2026-11-29). The authenticated Resource Plane
   publisher/read bridge remains blocked until Task 100 item 7 defines a
   Runtime producer and checkpoint handoff. The tagged PostgreSQL integration
   test compiles, but was skipped on 2026-11-29 because
   `HAKO_TEST_DATABASE_URL` is not configured.
4. [blocked] Implement `GET R/subprocess` with existing Run visibility, safe
   projection, `no-store`, and explicit unavailable behavior for unsupported
   Subprocesses. Add OpenAPI, TypeScript types, authorization and integration
   tests. Blocked until item 3's Resource Plane bridge provides an authorized
   state reader.
5. [blocked] Implement approval decision API with approver role checks, expected
   snapshot revision, idempotent decisions, and an atomic DSQL state/outbox
   update. Reject stale decisions with 409. No decision directly starts a
   Runtime; the authorized resume event must be consumed by the controller.
   Blocked until Task 100 items 7–9 establish approval creation and resume.
6. [blocked] Connect progress and approval controls in Task 101, including pending,
   approved, rejected, stale, and unavailable states. Add Playwright E2E.
   Blocked until items 4–5 have real backing state.
7. [blocked] Verify the full state publication → API read → approval → fenced resume
   flow with the Runtime adapter from Task 100 item 7. Until that adapter is
   available, keep this acceptance task blocked and the feature default-off.

## Safety boundaries

- S3 is the source of Subprocess execution state. DSQL stores only the current
  reference, revision, authorization and scheduling state.
- Public API responses contain no S3 key, checkpoint ref, raw subprocess error,
  prompt, model output, or credential data.
- An approval binds to one immutable snapshot revision and Run attempt.
- No automatic merge, publish, or Runtime resume occurs from a browser request.

