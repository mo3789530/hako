# Project Dev Containers in Hako Workspaces

Hako treats a checked-out repository as a project. Each project can keep its
own `.devcontainer/devcontainer.json` in Git, and Hako runs the Dev Container
CLI against that project's directory inside its Workspace VM.

## Cloud Hypervisor Workspace

Build the Workspace image with the rootless Workspace container runtime
enabled. The image build also requires a pinned `@devcontainers/cli` npm
archive, its version, and its SHA-256:

```sh
npm pack @devcontainers/cli@<version> --pack-destination /tmp
sha256sum /tmp/<produced-archive>.tgz

make build-workspace-microvm-image \
  HAKO_WORKSPACE_SERVICES_ENABLED=true \
  HAKO_DEVCONTAINER_CLI_ARCHIVE=/path/to/cli-<version>.tgz \
  HAKO_DEVCONTAINER_CLI_VERSION=<version> \
  HAKO_DEVCONTAINER_CLI_SHA256=<sha256> \
  ...the other required Workspace image inputs...
```

The image includes the CLI and `nerdctl`. The Workspace Agent gives
authenticated shell, exec, and browser IDE terminal processes the fixed
rootless containerd socket only when the Workspace Service runtime is enabled.
That socket stays inside the Workspace VM; the host's container socket is not
mounted into the VM.

## Run a project's configuration in Cloud Hypervisor

Run the commands from a project directory that already exists under
`/workspace`. Where Hako's repository checkout integration is enabled, a
repository Workspace uses `/workspace/<repository-name>`. The local Cloud
Hypervisor profile does not yet run the brokered GitHub checkout; populate its
project directory through `hako shell`/`git clone` or `hako cp` first. Then
start that project's Dev Container from `hako shell`, `hako exec`, or the
browser IDE terminal:

```sh
hako shell <tenant-id> <workspace-id>
devcontainer up \
  --docker-path /usr/local/bin/nerdctl \
  --workspace-folder /workspace/<repository-name>
```

Run a project command inside the same Dev Container with:

```sh
devcontainer exec \
  --docker-path /usr/local/bin/nerdctl \
  --workspace-folder /workspace/<repository-name> \
  npm test
```

Stop or remove that project's container with `devcontainer stop` or
`devcontainer down`, using the same `--docker-path` and `--workspace-folder`
arguments. Each project path has its own CLI-managed container identity and
configuration. The repository and files under `/workspace` persist across
Workspace suspend/resume. Rootless containerd's runtime state is ephemeral, so
the Dev Container may need to be started again after a cold VM restart.
For one-shot commands, `hako exec <tenant-id> <workspace-id> --timeout 5m --`
can prefix the same `devcontainer` command; use `hako shell` for image builds
that may take longer than five minutes.

The reference CLI reads the project's Dev Container configuration and runs
its lifecycle commands inside the project container. Those project commands
run with the permissions of that Workspace's rootless container runtime and
remain within the Workspace VM boundary.

## Podman Workspace

The Podman profile uses the host's rootless Podman runtime. Install the
Dev Container CLI on the host (for example, `npm install -g @devcontainers/cli`)
and start the Hako Workspace with
`make dev-local-workspace-web HAKO_LOCAL_WORKSPACE_RUNTIME=podman`. After
logging in to Hako, start the project through the Hako CLI:

```sh
hako devcontainer up <tenant-id> <workspace-id> /path/to/project
```

The CLI copies the project to the Workspace's persistent `/workspace` backing
directory the first time it runs, then invokes the host Dev Container CLI with
Podman. It reuses the copied project on later runs, so make subsequent edits
in that persistent copy or update it there with Git. Use the project directory
name (the source directory's basename) for later operations:

```sh
hako devcontainer exec <tenant-id> <workspace-id> <project-name> -- npm test
hako devcontainer stop <tenant-id> <workspace-id> <project-name>
hako devcontainer down <tenant-id> <workspace-id> <project-name>
```

The generated project containers receive Hako allocation labels. Hako pauses
them when the Workspace is suspended, resumes paused containers with the
Workspace, and removes the labeled containers when it is deleted. The CLI
checks the authenticated Workspace through the Hako API, then runs the host
Dev Container CLI; it does not mount the host Podman socket into a project
container. Set `HAKO_LOCAL_PODMAN_BINARY` or
`HAKO_DEVCONTAINER_CLI_BINARY` if either executable is not on `PATH`.

The Podman workflow is host-operated and does not provide `hako shell`,
`hako exec`, Gateway access, or browser IDE attachment to the project
container. The Cloud Hypervisor flow above provides those Workspace Agent
operations.

### GitHub access from a Podman Dev Container

For local Git over SSH, forward a dedicated SSH agent socket instead of
copying a private key into the project. Create a repository-specific GitHub
deploy key with read-only access, start a dedicated host agent, and add only
that key for a bounded time:

```sh
ssh-keygen -t ed25519 -f ~/.ssh/hako-repository-readonly -C hako-devcontainer
eval "$(ssh-agent -s)"
ssh-add -t 1h ~/.ssh/hako-repository-readonly
```

Add the public key in that GitHub repository's **Settings → Deploy keys**.
Deploy keys are limited to one repository and read-only by default, but
GitHub does not expire them automatically; remove the key from the repository
when it is no longer needed. A write-enabled deploy key grants repository
write access, so keep the default read-only setting unless pushes from the
container are required. See [GitHub deploy key guidance](https://docs.github.com/en/authentication/connecting-to-github-with-ssh/managing-deploy-keys).

Add this to the project's `.devcontainer/devcontainer.json` (merge the
properties if it already has `mounts` or `containerEnv`). Add it before the
first `hako devcontainer up`, or edit the persistent project copy path printed
by Hako; Hako reuses that copy on later runs:

```json
{
  "mounts": [
    "source=${localEnv:SSH_AUTH_SOCK},target=/run/hako-ssh-agent,type=bind"
  ],
  "containerEnv": {
    "SSH_AUTH_SOCK": "/run/hako-ssh-agent"
  }
}
```

Then run `hako devcontainer down` followed by `hako devcontainer up` so Podman
recreates the project container with the socket mount. Inside the container,
`ssh-add -l` should show the dedicated key, and `git ls-remote
git@github.com:<owner>/<repository>.git` checks read access. The private key
stays on the host, but any process in the container can ask the forwarded
agent to authenticate while that key is loaded. Use this only with trusted
project code and keep general-purpose personal keys out of the forwarded
agent. Dev Container mount interpolation reads `SSH_AUTH_SOCK` from the host
environment, which the Hako CLI inherits when it launches the Dev Container
CLI. `ssh-add -t 1h` limits how long the key is available in the agent; it
does not expire the GitHub deploy key, so remove the key from repository
settings when finished. Hako does not yet provide a short-lived GitHub App
credential helper for Podman Workspaces.

## Current limits

The Cloud Hypervisor integration is operated through Hako shell, exec, or the
browser IDE terminal. Hako's browser IDE still starts in the outer Workspace
VM, so the editor and extensions are not attached to the project's Dev
Container.
Projects in one Workspace share that Workspace's rootless container runtime;
project paths are lifecycle scopes, not separate security boundaries. The Dev
Container CLI uses a Docker-compatible command interface; projects that rely
on Docker features not implemented by the bundled `nerdctl` may need
configuration changes. Browser IDE attachment remains follow-up work. The
Podman profile has a separate host-operated workflow described above.

The `.devcontainer/devcontainer.json` in the Hako repository configures Hako's
own development environment. It is independent from project configurations
inside Hako Workspaces.
