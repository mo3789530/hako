# Task 102 — Subprocess Status and Approval API

Status: Local implementation complete. Live Resource Plane deployment and Task 100 AgentCore acceptance remain blocked on AWS staging. Parent: Task 100 items 7–10 and Task 101 FE-07.
Priority: P1. Snapshot contract, immutable stores, DSQL fenced adoption, the
read-only authenticated status endpoint, and local Runtime snapshot/checkpoint
handoff plus approval-backed resume are implemented. Live Resource Plane
deployment and AgentCore staging acceptance remain open.

Snapshot contract and immutable storage are locally implemented and verified
with Go tests (2026-11-29). The authenticated status reader checks the
DSQL-adopted reference against the immutable snapshot and current Run pins,
then omits storage refs. Its PostgreSQL integration test covers owner/requester
visibility and public response redaction. Owner/Admin decision API and UI
controls are implemented. Task 100's local Worker→handoff→fenced adoption→new
Attempt resume path is connected; deployed acceptance remains a staging gate.
An API-level integration test now composes signed handoff publication, status
read, Owner approval, and signed resume lookup; execution against PostgreSQL
remains pending because no local integration database is currently reachable.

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
   `internal/workloadagentcore/subprocess_snapshot_store.go` (2026-11-29). The
   AWS Emulator test now exercises S3 conditional save, identical retry, read,
   wrong-revision rejection, and delete (2026-11-29).
3. [partial] Persist the active snapshot reference/revision in DSQL with
   Run/attempt fencing and a transactional outbox event. Added migration
   `000196_workload_subprocess_state_ref.sql`, internal Workload Run fields,
   `AdoptSubprocessSnapshot`, and `SubprocessSnapshotAdopter`, which writes and
   digest-verifies the immutable object before the fenced DSQL transaction. The
   tagged PostgreSQL integration tests
   `TestCheckpointLeaseAndAdoptionAreFencedAndAtomic` and
   `TestSubprocessSnapshotAdopterPersistsThenFencedAdopts` pass against local
   PostgreSQL (2026-11-29); the latter also proves a delayed duplicate cannot
   adopt after its lease is consumed. `PausedProcessCheckpointAdopter` now writes
   and digest-verifies the Checkpoint and waiting snapshot, then adopts both
   references and transitions the Run to `waiting_approval` under one DSQL
   revision/attempt/lease fence. Its unit tests and
   `TestPausedProcessCheckpointAdoptionIsAtomic` pass against local PostgreSQL.
   The Resource Plane Worker now invokes protocol v2, saves paused Checkpoint
   and Snapshot objects, journals a bounded immutable ref, and retries handoff
   publication before stopping the Runtime. An HMAC-authenticated Control Plane
   route/client pair reloads and verifies both objects before the same DSQL
   fence; exact replay after an adopted response loss is idempotent. The
   endpoint is default-off unless its dedicated key and checkpoint/snapshot
   stores are supplied. A resume broker verifies the persisted DSQL decision
   and adopted refs before loading immutable material, and the Worker accepts
   that broker contract for a new attempt. The HMAC-authenticated HTTPS resume
   lookup endpoint and client are implemented and covered by local tests. The
   Worker and API can load S3 and Secret settings at startup. Terraform supplies optional routes, scoped IAM permissions, and settings.
   Live deployment and acceptance are pending, so production remains default-off. AWS is needed
   for managed-runtime acceptance.
4. [x] Implement `GET R/subprocess` with existing Run visibility, safe
   projection, `no-store`, and explicit unavailable behavior when no snapshot
   exists. Verify the DSQL reference against snapshot storage and current Run
   pins before returning it. Add OpenAPI/TypeScript generation and PostgreSQL
   authorization/redaction integration coverage (2026-11-29). Runtime state
   publication remains a Task 100 dependency.
5. [partial] Added Owner/Admin-only `POST R/subprocess/approvals/{approval_id}/decision`.
   It validates the immutable waiting snapshot and expected revision, requires
   an adopted Checkpoint with the same attempt and generation, records
   approve/reject idempotently, transitions the Run from `waiting_approval` to
   `queued`, and inserts the standard minimal `workload_run.schedule_requested`
   envelope in the same DSQL transaction so the existing Dispatcher/Scheduler
   creates a fresh attempt. The approval value remains authoritative in DSQL
   and is not copied into the queue payload. PostgreSQL integration verifies member denial, stale revision
   409, successful decision, identical retry, and conflicting retry 409
   (2026-11-29), including rejection when no restorable Checkpoint has been
   adopted. The standard Scheduler event is delivered through the existing
   Dispatcher route and causes a fresh attempt. Consuming the persisted decision
   and restoring the prior checkpoint in the Runtime remains Task 100 item 8.
6. [x locally] Connect progress and revision-bound Owner/Admin decision controls
   in Task 101, including safe conflict display and query refresh. Playwright
   verifies approval submission and hides controls from Members. Runtime
   checkpoint restoration remains a Task 100 dependency.
7. [implemented; PostgreSQL run pending] Added
   `TestSubprocessPublicationApprovalAndFencedResumeEndToEnd`, which persists a
   protocol-v2 paused Runtime result, publishes its signed handoff through the
   Control Plane route, reads the public state, approves it through the Owner
   API, and resolves a signed resume request for the fresh attempt. It also
   checks protocol-v2 encoding and rejection after a newer attempt supersedes
   the resume attempt. The test compiles; running it requires a reachable
   disposable database through `HAKO_TEST_DATABASE_URL`.

## Safety boundaries

- S3 is the source of Subprocess execution state. DSQL stores only the current
  reference, revision, authorization and scheduling state.
- Public API responses contain no S3 key, checkpoint ref, raw subprocess error,
  prompt, model output, or credential data.
- An approval binds to one immutable snapshot revision and Run attempt.
- No automatic merge, publish, or Runtime resume occurs from a browser request.

