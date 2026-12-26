# Task 104 — Project Dev Containers in Workspaces

Status: In progress. A project-level CLI path is implemented locally: the
Workspace image build installs a digest-pinned Dev Container CLI, and the Guest
Agent passes the Workspace's fixed rootless containerd socket to authenticated
shell, exec, and browser IDE terminal processes when the Workspace Service
runtime is enabled. Project setup instructions are in
[`docs/workspace-devcontainers.md`](../docs/workspace-devcontainers.md).
Workspace image build and real Cloud Hypervisor acceptance have not been run.
Podman now has host-operated `hako devcontainer` commands with Hako lifecycle
labels; real Podman acceptance has not been run. Browser IDE attachment
remains out of scope for this runtime slice.

Parent: Tasks 47, 84, 97, and 98.

## Goal

Let each repository-backed Workspace project use its own
`.devcontainer/devcontainer.json` inside that Workspace's local MicroVM, while
keeping project code and container runtime state scoped to the Workspace.

## Work

- Bundle an exact-version `@devcontainers/cli` package in the Workspace image
  and verify the supplied npm archive against its SHA-256 and package version.
- Keep rootless containerd access within the Guest Agent. Workspace `exec`
  commands receive only the fixed per-Workspace containerd socket when the
  Service runtime is enabled.
- Use each project directory under `/workspace` as the Dev Container
  workspace folder. Expose the Guest-local rootless runtime to authenticated
  `hako shell`, `hako exec`, and browser IDE terminal processes. Preserve each
  project's checkout and its own Dev Container config across Workspace
  suspend/resume.
- For Cloud Hypervisor local Workspaces, accept a populated project directory
  through `hako cp` or a user-run checkout until Task 97's brokered repository
  checkout workflow has a local-provider adapter.
- Document `devcontainer up`, `exec`, `stop`, and `down` through Hako shell,
  exec, and the browser IDE terminal. The Workspace VM is the security
  boundary; project paths share the Workspace's rootless runtime.
- Validate the Dev Container CLI's Docker command usage against the pinned
  rootless `nerdctl` version. Define clear failures for unsupported Docker
  options and unsupported configurations.
- Keep generated container resources associated with the project path and
  Workspace identity. Ensure a cold VM restart can reconstruct the project
  environment from its checked-out config. For Podman, provide authenticated
  `hako devcontainer up`, `exec`, `stop`, and `down` commands that copy a
  project into persistent Workspace storage and use host Podman, with Hako
  suspend, resume, and delete managing the labeled project containers.
- Follow up with browser IDE attachment so code-server and its terminal use
  the project container environment. The Podman host workflow does not expose
  Workspace Agent shell or exec operations.

## Acceptance criteria

- Two project directories in one Workspace can each start and address their
  own Dev Container without confusing container identity or source mounts.
- A project with a supported image-based or Dockerfile-based configuration
  starts, runs a command through `devcontainer exec`, and can be stopped and
  removed through `hako exec`.
- On the local Podman profile, authenticated Hako CLI commands start, execute
  in, stop, and remove a project Dev Container, and Workspace lifecycle
  operations manage the labeled project containers.
- Project source remains available after cold suspend/resume, and the
  Dev Container can be recreated without re-checking out or overwriting user
  changes.
- Rootless containerd commands execute only through the fixed Guest-local
  socket. No host container socket is exposed.
- Local Cloud Hypervisor acceptance covers the real Guest image and at least
  one repository configuration. Deployed AWS MicroVM acceptance remains a
  separate gate.
