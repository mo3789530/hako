# Task 103 — Web Console Workload Artifact Download

Status: Local implementation complete. The Control Plane resolves a trusted
HTTPS Gateway origin by Resource Plane, and the Gateway permits only configured
Console origins for artifact CORS. Browser delivery remains disabled by default
until operators configure the exact origin, Gateway allowed origin, Workspace
Session Secret, and artifact bucket/prefix. Parent: Task 87 and Task 101 FE-09.
Priority: P2.

## Goal

Allow an authorized Run viewer to download an artifact from the Web Console
through the pinned Resource Plane Gateway, preserving Task 87's ticket,
integrity, authorization, and no-Control-Plane-proxy guarantees.

## Implementation tasks

1. [x] Define how the authenticated Console obtains the correct Resource Plane
   Gateway origin without exposing internal S3 references or accepting a
   caller-selected origin. `HAKO_RESOURCE_PLANE_ARTIFACT_GATEWAY_ORIGINS` is a
   trusted per-Plane HTTPS map; the ticket API constructs the exact artifact
   URL. The Control Plane reads the per-Plane Workspace Session HMAC Secret
   through a dedicated IAM allowlist.
2. [x] Add direct browser delivery through the Resource Plane Gateway. The
   Gateway requires TLS and a one-artifact short-lived bearer ticket; CORS
   preflight permits only exact configured HTTPS origins and the Authorization
   header. The Console rejects redirects, checks identity/size/expiry, and
   verifies response and computed SHA-256 before saving bytes.
3. [x] Add the ticket operation to OpenAPI and regenerate frontend API types.
4. [x] Add download actions to Run detail and Playwright coverage for successful
   download and digest mismatch. Existing API/Gateway tests cover Tenant
   authorization, one-artifact ticket binding, TLS, and origin denial.

## Deployment acceptance

Terraform accepts the trusted origin map and exact Secret ARN map, both empty
by default. Each Resource Plane must configure its Gateway `allowed_origins`
with the Console HTTPS origin and enable its artifact bucket/prefix. No AWS
deployment, public DNS, or live S3 download was performed.
