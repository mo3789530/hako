# Initial host setup for local KVM Workspaces

This playbook prepares a CentOS Stream 9+ or Ubuntu 22.04+ VM to run Hako's
local Cloud Hypervisor Workspace runtime on the same VM as the Hako
application. It does not deploy or start the application.

## Security boundary

- `/dev/kvm` is assigned to the `kvm` group with mode `0660`.
- The dedicated `hako-local-workspace` account is the only Hako account added
  to `kvm`. It owns the local VM state and journal directories.
- The `hako-app` account is created separately and the playbook fails if it
  can read and write `/dev/kvm`.
- The local operation worker gets the `hako-local-workspace` group for its
  private Unix socket, but it is not added to `kvm`.
- SELinux and AppArmor are left enabled. The playbook does not open network
  ports or edit cloud security groups.

Only the local Workspace reconciler should launch Cloud Hypervisor. Keep the
API, Web Console, and database worker out of the `kvm` group. An application
compromise must not grant direct KVM access.

## Prerequisite

The target VM must already receive nested virtualization from its outer
hypervisor. KVM cannot be enabled from inside a guest VM when the outer
hypervisor does not expose it. The playbook loads the KVM kernel modules,
checks that `/dev/kvm` exists, and verifies that only the Workspace runtime
account can use it; it fails closed otherwise. Cloud Hypervisor currently
documents Linux 6.8 as its minimum host kernel for required KVM functionality,
so the playbook rejects older kernels. Ubuntu 22.04 hosts need a suitable HWE
kernel, and CentOS hosts need a kernel at or above that requirement.

Prepare an inventory from the example and select a reachable Linux VM:

```sh
cp deploy/ansible/inventory.example.yml /tmp/hako-inventory.yml
```

Edit the host address and SSH user, then run:

```sh
ansible-playbook -i /tmp/hako-inventory.yml deploy/ansible/site.yml --ask-become-pass
```

The play uses Ansible built-ins only. It installs `e2fsprogs`, `util-linux`,
`kmod`, and `udev`/`systemd-udev`, creates restricted service accounts, and
sets up private state/config directories.

## SSH and logs

Ansible connects with the SSH account and key configured in the inventory or
your SSH agent, then uses `become` for host setup. The SSH daemon stays enabled
for Ansible and emergency management, but the playbook disables root login,
password login, and keyboard-interactive login. It allows only the users in
`hako_ssh_allowed_users` (by default, the Ansible connection user) and requires
public-key authentication. Before restarting sshd it checks each user's
`authorized_keys`, validates the effective configuration, and reconnects over
SSH. Keep port 22 behind the existing bastion/security-group policy; the
playbook does not open or close network firewall rules. This is host SSH for
Ansible; Workspace guest SSH is configured with the Guest image and is outside
this initial host setup.

This is initial host setup only, so it does not install Hako systemd services
or a log collector. It configures persistent journald storage with a maximum
retention of 90 days and a 1 GiB size cap. The size cap can remove logs sooner
on a busy host. This policy applies to the whole VM, including sshd logs.
During a later app deployment, service stdout/stderr should go to journald;
inspect it with `journalctl -u <unit>`. The local Cloud Hypervisor driver keeps
per-allocation state and logs below `/var/lib/hako/local-workspace`, which is
private to the runtime account and is removed when the Workspace is deleted.
The playbook does not configure remote log shipping. When reconciler and worker
units are installed, configure both with
`HAKO_LOCAL_WORKSPACE_CONTROLLER_SOCKET_GID` set to the numeric GID of
`hako-local-workspace`; the worker should join that group without joining
`kvm`.

## Optional Cloud Hypervisor binary install

Cloud Hypervisor is not taken from an unpinned remote URL. To install a
reviewed binary, set both variables in a private inventory or command-line
extra vars:

```yaml
hako_cloud_hypervisor_binary_source: /srv/hako-artifacts/cloud-hypervisor
hako_cloud_hypervisor_binary_sha256: <64-character-sha256>
```

Ansible verifies the controller-side file digest before copying it to
`/usr/local/bin/cloud-hypervisor`, owned by root and not writable by the
runtime account. Guest kernel/initrd and the Workspace services are deployed
separately by the application release workflow.

The `hako-local-workspace` account can access KVM and private runtime state;
`hako-app` and `hako-local-workspace-worker` cannot. Keep credentials and
application configuration under the normal deployment secret-management
process. This initial setup playbook contains no database password or API
secret.

Upstream references: [Cloud Hypervisor host requirements](https://github.com/cloud-hypervisor/cloud-hypervisor#host-os),
[Ubuntu KVM setup](https://ubuntu.com/server/docs/virtualization-libvirt/), and
[Red Hat VM security guidance](https://docs.redhat.com/en/documentation/red_hat_enterprise_linux/9/html/configuring_and_managing_virtualization/securing-virtual-machines-in-rhel_configuring_and_managing_virtualization).
