# Hako Web Console

Install dependencies with `bun install --frozen-lockfile`, then run `bun run dev`.
Use `bun run build` for type checking and the production build.
Run `bun run test` for unit tests and `bun run test:e2e` for Playwright.
The Tenant page links to Workspace management, where authenticated users can
create, inspect, suspend, resume, and delete their visible Workspaces. For the
loopback local identity provider and Control Plane profile, run
`make dev-local-workspace-web` from the repository root. This starts the local
API, loopback identity provider, Workspace worker/controller, and Vite server;
the development PostgreSQL container must already be set up. It uses Cloud
Hypervisor when its binary and launch profile are configured, otherwise it
uses rootless Podman. Set `HAKO_LOCAL_WORKSPACE_RUNTIME` to choose explicitly.
The public console API contract is `openapi.yaml`; run `bun run api:generate`
after changing it and `bun run api:check` to verify the generated TypeScript
types. The generator is isolated under `codegen/` so its TypeScript 5 peer
dependency does not replace the application's TypeScript 7 compiler.
Install Playwright Chromium with `bunx playwright install chromium`, or set
`HAKO_CHROMIUM_PATH` to a compatible local Chromium executable.

Set `VITE_COGNITO_ISSUER` to the Cognito User Pool issuer URL and
`VITE_COGNITO_CLIENT_ID` to the public application client ID before building.
Register `<web-origin>/auth/callback` as a Cognito callback URL and enable
authorization code flow with the `openid email profile hako/api` scopes.
Register `<web-origin>/` as an allowed sign-out URL for the same client.
The API Gateway authorizer and backend must accept the selected client ID.

Route `/v1/*` to the Hako API on the same origin and serve `index.html`
for frontend routes, including `/auth/callback`. Access and refresh tokens
are stored in session storage for the current browser tab. Token expiry triggers
a refresh when possible and otherwise prompts for login. Logout clears the
local session and redirects through the Cognito managed-login logout endpoint.
For local development, set `HAKO_DEV_API_TARGET` to the API origin to proxy
`/v1` requests through Vite. Register the local callback and sign-out URLs
with the Cognito application client when testing authentication locally.

The Run list requests the `agent` kind from the Workload API. Its total and
page navigation apply to agent runs visible to the current user.
