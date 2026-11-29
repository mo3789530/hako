# Task 103 — Web Console Workload Artifact Download

Status: Blocked on an approved browser delivery contract. Parent: Task 87 and
Task 101 FE-09. Priority: P2.

## Goal

Allow an authorized Run viewer to download an artifact from the Web Console
through the pinned Resource Plane Gateway, preserving Task 87's ticket,
integrity, authorization, and no-Control-Plane-proxy guarantees.

## Implementation tasks

1. [blocked] Define how the authenticated Console obtains the correct Resource Plane
   Gateway origin without exposing internal S3 references or accepting a
   caller-selected origin. Reuse the existing short-lived artifact ticket.
   Existing Gateway delivery is Resource Plane-scoped and configured for the
   CLI via `HAKO_ARTIFACT_GATEWAY_URL`; the browser has no authorized public
   Gateway discovery or routing contract. A deployable ingress decision is
   needed before implementation.
2. [blocked] Add a same-origin, tenant-scoped download handoff or an explicitly
   configured browser-accessible Gateway route. Enforce TLS, origin/host
   allowlisting, ticket expiry, artifact ID binding, response size, and digest.
3. [blocked] Add OpenAPI and generated frontend API types for the chosen handoff.
4. [blocked] Add download actions to Run detail and tests for authorization denial,
   expired/mismatched ticket, Gateway errors, digest mismatch, and successful
   download.

## Dependencies

Task 87's ticket and Gateway stream are implemented. The browser delivery
contract and deployed Gateway reachability/CORS policy are not defined, so do
not expose a raw Gateway origin from user input or proxy large artifact bodies
through the Control Plane by default.

