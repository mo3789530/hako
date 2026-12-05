# Repository access by team

## Work items

- [x] TEAM-01 Define roles, protected resources, and rollout rules.
- [x] TEAM-02 Add DSQL migrations and audited Owner/Admin management APIs. PostgreSQL integration covers creation, rename, deletion, grant changes, duplicate requests, and cross-tenant rejection.
- [x] TEAM-03 Resolve direct and team grants in the shared repository policy. PostgreSQL covers grant precedence, membership removal and rejoin, and installation rebinding.
- [x] TEAM-04 Apply repository authorization to repository discovery and the existing Workload Run routes. Test two teams with different repositories in a single installation, wrong-repository requests, and visibility after revocation. Apply the same policy to Spec Kit approval routes when they land on this branch.
- [x] TEAM-05 Apply repository authorization to artifacts, Preview, Workspace, and Software Catalog. PostgreSQL integration covers revoked artifacts, Preview session lookup, and Workspace visibility.
- [x] TEAM-06 Add Web Console team administration, OpenAPI types, and browser coverage for management actions and member denial.
- [ ] TEAM-07 Staging activation and assignment of real grants are blocked pending the target tenant inventory and deployment. The local acceptance fixture exercises team administration, discovery, runs, artifact ticket use, Preview, and Workspace.

## Policy

Keep one existing Hako tenant and its GitHub App installation. Create Hako teams in that tenant, add current tenant members, and grant a team access to a repository identified by tenant, installation, and GitHub repository ID. A user can belong to several teams. The highest current direct or team grant applies. Every grant requires an active repository binding. Membership join timestamps and installation binding timestamps invalidate stale grants.

| Surface | Required access |
| --- | --- |
| Team names, membership, and repository grants | Tenant Owner/Admin |
| Installation/repository discovery | Tenant Owner/Admin or eligible repositories visible to the member |
| Workload list, run and publication status, artifact metadata and download | Repository read plus the existing requester restriction for members |
| New Job/Coding Agent Run and run cancellation | Repository operate, plus requester restriction for cancellation |
| Spec Kit decisions and publication | Existing Owner/Admin or operation-specific policy plus repository authorization |
| Preview list and sessions | Repository read plus existing Preview lifecycle checks |
| Repository Workspace list/detail and service reads | Repository read plus existing Workspace visibility |
| Repository Workspace creation, changes, shell and port sessions | Repository operate plus existing Workspace ownership and session rules |
| Repository and catalog settings | Existing administrative role; member catalog reads are filtered by repository permission |
| Tenant resources without a repository | Existing tenant policy |
| Webhook, execution and credential callbacks | Existing service authentication and persisted execution scope |

Invisible repositories and child resources return 404. Insufficient permission on a visible resource returns 403 where the existing response contract permits it. SQL visibility filtering precedes pagination and totals. The server derives each child resource's repository from its stored parent.

Initial administration uses Hako memberships. GitHub Teams synchronization is a separate feature. Production rollout must include an explicit grant import and acceptance of every access path before enforcement is enabled.

## Staging rollout

1. Apply the team migrations and deploy the API and Console with repository authorization disabled. Expose team setup with `HAKO_GITHUB_APP_MANAGEMENT_ENABLED=true`.
2. Inventory the staging tenant's active installations, repositories, and members. Record required Viewer and Operator access with the tenant Owner/Admin. Configure the agreed grants through the management API or Console. Check existing individual grants alongside the team grants.
3. Set `enable_repository_authorization=true` in the staging Control Plane module, or set `HAKO_REPOSITORY_AUTHORIZATION_ENABLED=true` on the staging API. Confirm repository lists, counts, direct URLs, Job and Coding Agent creation, cancellation, Preview/Workspace sessions, and artifact downloads with real staging identities. Check unauthorized cross-tenant and same-tenant requests.
4. Remove a representative team membership in staging and verify that the issued artifact ticket can no longer start a download, existing Preview/Workspace connections lose authorization on the next gateway recheck, and that restoring access requires an explicit current assignment. The Gateway rechecks sessions every 15 seconds by default, configurable up to one minute. An already authorized artifact transfer is bounded by the ticket expiration, at most two minutes from issuance.

## Local verification

- `go test ./...`, OpenAPI generated types, the TypeScript/Vite build, Bun unit tests, and all 19 Playwright scenarios passed.
- The targeted PostgreSQL tests passed, including `TestRepositoryTeamsScopeRunAndDiscoveryRoutes`, `TestRepositoryAuthorizationScopesGrants`, and `TestRepositoryPreviewSessionIsTenantScopedAndFencedByPreviewLifecycle`.
- The broader tagged integration run failed in `TestResourcePlaneWorkloadSpecRouteAuthenticatesAndRevalidatesCurrentAttempt` and `TestCheckpointLeaseAndAdoptionAreFencedAndAtomic`. Both failures reproduced against the unchanged branch base, `fd4ae67`, using the same disposable PostgreSQL instance.
