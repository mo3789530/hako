# Local Workspace with Cloud Hypervisor

The Linux host-local Workspace provider uses Cloud Hypervisor on KVM. The
managed AWS Lambda MicroVM provider is a separate implementation and is not
changed by this migration.

## Host requirements

- Linux with readable and writable `/dev/kvm` and KVM API version 12.
- Cloud Hypervisor v54.1 or a compatible release, plus `mkfs.ext4`.
- A readable host kernel with built-in ext4 support and an initramfs containing
  the Workspace Guest. The Guest kernel must enable virtio-vsock.
- A private state directory owned by the controller user.

Run `make check-local-workspace-microvm-host CLOUD_HYPERVISOR=/path/to/cloud-hypervisor`
to check the executable and KVM API. `make smoke-local-workspace-microvm-boot`
boots a disposable Guest, verifies ext4 `/workspace`, probes the fixed Agent
vsock endpoint, orderly-suspends, cold-boots from the same disk, and verifies
persistence. Set `CLOUD_HYPERVISOR_KERNEL` and
`CLOUD_HYPERVISOR_INITRD` to select the Guest kernel and initramfs.

Build the local processes with `make build-local-workspace-stack`. Configure
the reconciler with `HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY`,
`HAKO_LOCAL_CLOUD_HYPERVISOR_STATE_DIR`,
`HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC`,
`HAKO_LOCAL_WORKSPACE_JOURNAL_DIR`, `HAKO_LOCAL_WORKSPACE_CONTROLLER_SOCKET`,
`HAKO_LOCAL_RESOURCE_PLANE_ID`, and `HAKO_LOCAL_WORKSPACE_GATEWAY_ORIGIN`.
Configure the Gateway with
`HAKO_WORKSPACE_RUNTIME_IMPLEMENTATION=cloud-hypervisor-local`,
`HAKO_LOCAL_CLOUD_HYPERVISOR_STATE_DIR`, and
`HAKO_LOCAL_WORKSPACE_JOURNAL_DIR`; its existing TLS, session verification,
key, lookup, and lease settings remain required. Generate the private base
launch profile with `scripts/make-local-cloud-hypervisor-launch-spec.py` and
the selected kernel and initrd.

## Web Console

`make dev-local-workspace-web` builds and starts the local API, loopback-only
identity provider, Workspace Outbox worker, local Workspace reconciler, and
Vite Web Console. It applies database migrations and seeds the development
Tenant and both local Resource Planes. The persistent `hako-dev-postgres`
container must already exist when no PostgreSQL server is listening on
`127.0.0.1:5432`; the command starts it in that case. If a server already owns
the port, the command uses that database instead. Press Ctrl-C to stop the
application processes. The PostgreSQL container and local Workspace data
remain available for the next run.

Open `http://127.0.0.1:5173`, select the seeded Tenant, and open **Workspace**.
The local profile automatically signs in as `hako-local-user`. Workspace
requests go through the API and Outbox worker to the selected local runtime.
The page tracks asynchronous state changes and supports suspend, resume, and
delete.

The local runtime can be selected when starting the stack. If Cloud Hypervisor
binary and launch-profile paths are configured, the command selects Cloud
Hypervisor; otherwise it uses Podman. Set `HAKO_LOCAL_WORKSPACE_RUNTIME`
explicitly to override that choice. Cloud Hypervisor requires a Linux host
with KVM, a launch profile, and the binary paths described above:

Project Dev Containers use the Cloud Hypervisor Guest Agent and rootless
containerd. Build the Guest image with
`HAKO_WORKSPACE_SERVICES_ENABLED=true` and the pinned Dev Container CLI inputs
described in [Workspace Dev Containers](workspace-devcontainers.md). The
Podman Workspace profile supports project Dev Containers through the Hako CLI
and the host's rootless Podman runtime; it does not use the Guest Agent.

```sh
HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY=/usr/bin/cloud-hypervisor \
HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC=/path/to/cloud-hypervisor-launch.json \
HAKO_DEFAULT_WORKSPACE_IMAGE=localhost/hako-workspace-init:local-native \
make dev-local-workspace-web
```

For a local Podman container, select the `podman` runtime instead. This mode
does not require KVM or a Cloud Hypervisor launch profile. It creates one
rootless Podman container per Workspace, mounts a persistent private
`/workspace` directory, pauses and unpauses containers for suspend and resume,
and removes the container and its data on delete. The image must contain
`/bin/sh` and `sleep` for the default command. Set
`HAKO_LOCAL_PODMAN_COMMAND_JSON` to a JSON string array to override the image
command; use `[]` to run the image's configured default:

Project Dev Containers on this profile use the Hako CLI and persistent
Workspace directory described in
[Workspace Dev Containers](workspace-devcontainers.md).

```sh
HAKO_LOCAL_WORKSPACE_RUNTIME=podman \
HAKO_LOCAL_PODMAN_IMAGE=docker.io/library/alpine:3.22 \
HAKO_LOCAL_PODMAN_COMMAND_JSON='["sleep","infinity"]' \
make dev-local-workspace-web
```

Podman is the local Workspace runtime selector; the Web Console remains
provider agnostic. The Podman profile currently provides container lifecycle
and persistent `/workspace` storage. It does not expose the MicroVM vsock
Gateway or its interactive Hako Workspace Agent. Run one local runtime profile
at a time; delete its Workspaces before switching profiles. Startup rejects a
switch while non-deleted Workspaces remain on the other local Resource Plane.

The local identity provider serves OIDC discovery, PKCE code exchange, and
JWKS for the browser Console. It issues one local development identity and
binds to loopback only. The Vite server proxies `/v1` to the local API, which
defaults to `http://127.0.0.1:8080` and can be changed with
`HAKO_DEV_API_TARGET`. The API continues to enforce the seeded user's Tenant
membership when the Console creates or manages a Workspace.

## Runtime behavior

The durable Workspace journal and ext4 data disk are independent of a VMM
process. Each allocation launches Cloud Hypervisor with a private Unix API
socket, a fixed host-private VSOCK socket, a virtio disk, and pinned kernel and
initramfs digests. The host invokes the Cloud Hypervisor CLI with boot
configuration; it then uses the HTTP API to inspect VM state and request
orderly power-off. Reconciliation retains generation fencing and refuses to
replace a VM until the Guest confirms filesystem quiescence.

The host connects to the VSOCK Unix socket and sends `CONNECT <port>\n`. The
tested Cloud Hypervisor v54.1 host interface then returns `OK <host-port>\n`;
the host consumes only that line, preserving any Guest application bytes that
follow it. The Workspace Agent then speaks its existing authenticated
HTTP/WebSocket protocol on the stream. Cloud Hypervisor's published guide
documents the CONNECT-prefixed stream flow and separately calls out the ACK
for SEQPACKET, so keep this handshake covered by the real version-pinned smoke.
The Agent and control ports are fixed at 7000 and 7001; callers cannot choose
arbitrary Guest ports through this dialer.

## Firecracker state transition

This implementation changes the local provider binding from
`firecracker_local` to `cloud_hypervisor_local`, and changes local allocation
IDs from `fc_` to `ch_`. It does not attach to or convert a live Firecracker
process. Before switching an existing host, stop new local allocations and
shut down the old reconciler; preserve or export each Workspace disk before
removing the old allocation state. Recreate/rebind Workspaces through the
Cloud Hypervisor provider. Managed Lambda MicroVM bindings are unaffected.

## Verification status

Unit and package tests cover launch argument validation, private socket paths,
fixed-port VSOCK routing, operation reconciliation, and resource binding. The
real-KVM smoke is the acceptance gate for process lifecycle, Agent heartbeat,
orderly shutdown, cold resume, disk persistence, and cleanup. Passing this local
smoke does not validate the separately managed AWS Lambda MicroVM path or its
EFS/network behavior.

[Task 98](../tasks/task-98-local-workspace-microvm.md) retains historical
Firecracker results. Those results do not constitute Cloud Hypervisor
acceptance.

## Workspace placement and operation delivery

The API selects a provider for new Workspaces through
`HAKO_WORKSPACE_RESOURCE_PLANE_PROVIDER`. Use `aws`, `cloud-hypervisor`, or
`podman`. The default is `aws`, with the existing `local` and `local-podman`
region profiles selecting Cloud Hypervisor and Podman respectively. Region,
Tenant placement policy, and capacity still apply within the selected provider.
Existing Workspaces retain their Resource Plane.

The AWS dispatcher leases Workspace commands for AWS planes and sends them to
their configured queues. Each local worker takes only commands addressed to
its `HAKO_LOCAL_RESOURCE_PLANE_ID`. Set the same ID on its reconciler and give
the pair the same private controller socket. Local workers use PostgreSQL and
the Unix socket for command delivery.

To add VM hosts, give each host a distinct Cloud Hypervisor Resource Plane ID,
register the planes in a common region, and report each host's own capacity and
health to the Control Plane. The scheduler can then choose among eligible
planes for new Workspaces. The current worker binding provides the command
routing boundary for that topology. Host registration and heartbeat automation,
VM failover, and disk migration still need separate implementations. VM
journals and disks stay on the host that owns the allocation.
