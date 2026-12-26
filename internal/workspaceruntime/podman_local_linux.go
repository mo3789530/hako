//go:build linux

package workspaceruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/resourcecontroller"
)

var localPodmanAllocationIDPattern = regexp.MustCompile(`^pod_[a-f0-9]{32}$`)
var localPodmanContainerIDPattern = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

// LocalPodmanWorkspaceLaunchSpec contains only host-approved image data. The
// container command, networking, labels, and persistent mount are owned by the
// local driver and cannot be supplied by an Operation.
type LocalPodmanWorkspaceLaunchSpec struct {
	Image       string             `json:"image"`
	Command     []string           `json:"command"`
	TenantID    domain.TenantID    `json:"tenant_id"`
	WorkspaceID domain.WorkspaceID `json:"workspace_id"`
}

// PodmanLocalWorkspaceLaunchResolver returns one fixed local image profile.
// This is a developer-only backend; the API's normal placement policy chooses
// its Resource Plane and never accepts an image from the browser.
type PodmanLocalWorkspaceLaunchResolver struct {
	payload []byte
}

func NewPodmanLocalWorkspaceLaunchResolver(image string) (*PodmanLocalWorkspaceLaunchResolver, error) {
	return NewPodmanLocalWorkspaceLaunchResolverWithCommand(image, []string{"/bin/sh", "-c", "while :; do sleep 3600; done"})
}

func NewPodmanLocalWorkspaceLaunchResolverWithCommand(image string, command []string) (*PodmanLocalWorkspaceLaunchResolver, error) {
	image = strings.TrimSpace(image)
	if !validLocalPodmanImage(image) || !validLocalPodmanCommand(command) {
		return nil, errors.New("local Podman Workspace image is invalid")
	}
	payload, err := json.Marshal(LocalPodmanWorkspaceLaunchSpec{Image: image, Command: append([]string(nil), command...)})
	if err != nil {
		return nil, errors.New("encode local Podman Workspace profile")
	}
	return &PodmanLocalWorkspaceLaunchResolver{payload: payload}, nil
}

func (r *PodmanLocalWorkspaceLaunchResolver) ResolveLocal(ctx context.Context, command resourcecontroller.Command) ([]byte, error) {
	if r == nil || ctx == nil || ctx.Err() != nil || command.Type != domain.OperationEnsureRunning ||
		!validLocalPodmanIdentity(string(command.TenantID)) || !validLocalPodmanIdentity(string(command.WorkspaceID)) ||
		command.ResourcePlaneID == "" || command.WorkspaceRevision < 1 {
		return nil, ErrSpecification
	}
	var spec LocalPodmanWorkspaceLaunchSpec
	if json.Unmarshal(r.payload, &spec) != nil {
		return nil, ErrSpecification
	}
	spec.TenantID, spec.WorkspaceID = command.TenantID, command.WorkspaceID
	payload, err := json.Marshal(spec)
	if err != nil {
		return nil, ErrSpecification
	}
	return payload, nil
}

// LocalPodmanWorkspaceDriver manages single-user development containers with
// rootless Podman. Each allocation gets an owner-only persistent /workspace
// directory; deleting the Workspace removes only its labelled container and
// that directory.
type LocalPodmanWorkspaceDriver struct {
	binaryPath string
	stateDir   string
	startup    time.Duration
	stop       time.Duration
}

type LocalPodmanWorkspaceDriverConfig struct {
	BinaryPath     string
	StateDirectory string
	StartupTimeout time.Duration
	StopTimeout    time.Duration
}

func NewLocalPodmanWorkspaceDriver(config LocalPodmanWorkspaceDriverConfig) (*LocalPodmanWorkspaceDriver, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("local Podman Workspace runtime requires a non-root user")
	}
	binary := strings.TrimSpace(config.BinaryPath)
	if binary == "" {
		var err error
		binary, err = exec.LookPath("podman")
		if err != nil {
			return nil, errors.New("Podman executable is unavailable")
		}
	}
	absBinary, err := filepath.Abs(binary)
	if err != nil {
		return nil, errors.New("resolve Podman executable")
	}
	info, err := os.Stat(absBinary)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return nil, errors.New("Podman executable must be a regular executable file")
	}
	checkCtx, cancelCheck := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelCheck()
	check := exec.CommandContext(checkCtx, absBinary, "info", "--format", "{{.Host.Security.Rootless}}")
	rootless, err := check.Output()
	if err != nil || strings.TrimSpace(string(rootless)) != "true" {
		return nil, errors.New("local Workspace Podman runtime must be available in rootless mode")
	}
	stateDir := strings.TrimSpace(config.StateDirectory)
	if !filepath.IsAbs(stateDir) || filepath.Clean(stateDir) != stateDir {
		return nil, errors.New("Podman Workspace state directory must be a clean absolute path")
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, errors.New("create Podman Workspace state directory")
	}
	stateInfo, err := os.Lstat(stateDir)
	stateStat, ok := func() (*syscall.Stat_t, bool) {
		if stateInfo == nil {
			return nil, false
		}
		value, valid := stateInfo.Sys().(*syscall.Stat_t)
		return value, valid
	}()
	if err != nil || !stateInfo.IsDir() || stateInfo.Mode()&os.ModeSymlink != 0 || stateInfo.Mode().Perm()&0077 != 0 ||
		!ok || stateStat.Uid != uint32(os.Getuid()) {
		return nil, errors.New("Podman Workspace state directory must be a private owned directory")
	}
	startup := config.StartupTimeout
	if startup <= 0 || startup > 10*time.Minute {
		startup = 2 * time.Minute
	}
	stop := config.StopTimeout
	if stop <= 0 || stop > 2*time.Minute {
		stop = 15 * time.Second
	}
	return &LocalPodmanWorkspaceDriver{binaryPath: absBinary, stateDir: stateDir, startup: startup, stop: stop}, nil
}

func (d *LocalPodmanWorkspaceDriver) EnsureRunning(ctx context.Context, allocationID string, payload []byte) error {
	if d == nil || ctx == nil || !localPodmanAllocationIDPattern.MatchString(allocationID) {
		return ErrSpecification
	}
	spec, err := decodeLocalPodmanWorkspaceLaunchSpec(payload)
	if err != nil {
		return err
	}
	if err := d.ensureWorkspaceDirectory(allocationID); err != nil {
		return err
	}
	status, image, commandDigest, tenantID, workspaceID, exists, err := d.inspect(ctx, allocationID)
	if err != nil {
		return err
	}
	if !exists {
		workspaceDir := filepath.Join(d.stateDir, allocationID, "workspace")
		commandCtx, cancel := context.WithTimeout(ctx, d.startup)
		defer cancel()
		commandArgs := []string{"run", "--detach", "--pull=missing", "--restart=no",
			"--name", d.containerName(allocationID),
			"--label", "io.hako.local-managed=true",
			"--label", "io.hako.local-runtime=podman",
			"--label", "io.hako.workspace-container=true",
			"--label", "io.hako.allocation-id=" + allocationID,
			"--label", "io.hako.tenant-id=" + string(spec.TenantID),
			"--label", "io.hako.workspace-id=" + string(spec.WorkspaceID),
			"--label", "io.hako.image=" + spec.Image,
			"--label", "io.hako.command-sha256=" + localPodmanCommandDigest(spec.Command),
			"--volume", workspaceDir + ":/workspace:Z",
			"--workdir", "/workspace", spec.Image}
		commandArgs = append(commandArgs, spec.Command...)
		_, err := d.run(commandCtx, commandArgs...)
		if err != nil {
			return errors.New("start local Podman Workspace container")
		}
		status, _, _, tenantID, workspaceID, exists, err = d.inspect(ctx, allocationID)
		if err != nil || !exists || status != "running" {
			return errors.New("local Podman Workspace container did not become running")
		}
		if tenantID != string(spec.TenantID) || workspaceID != string(spec.WorkspaceID) {
			return errors.New("local Podman Workspace identity does not match its launch profile")
		}
		return d.resumeDevContainerContainers(ctx, allocationID)
	}
	if tenantID != string(spec.TenantID) || workspaceID != string(spec.WorkspaceID) {
		return errors.New("local Podman Workspace identity does not match its launch profile")
	}
	if image != spec.Image {
		return errors.New("local Podman Workspace container image does not match its launch profile")
	}
	if commandDigest != localPodmanCommandDigest(spec.Command) {
		return errors.New("local Podman Workspace container command does not match its launch profile")
	}
	if status == "paused" {
		if _, err := d.run(ctx, "unpause", d.containerName(allocationID)); err != nil {
			return errors.New("resume local Podman Workspace container")
		}
		return d.resumeDevContainerContainers(ctx, allocationID)
	}
	if status != "running" {
		if _, err := d.run(ctx, "start", d.containerName(allocationID)); err != nil {
			return errors.New("start existing local Podman Workspace container")
		}
	}
	return d.resumeDevContainerContainers(ctx, allocationID)
}

func (d *LocalPodmanWorkspaceDriver) Suspend(ctx context.Context, allocationID string) error {
	if d == nil || ctx == nil || !localPodmanAllocationIDPattern.MatchString(allocationID) {
		return ErrSpecification
	}
	status, _, _, _, _, exists, err := d.inspect(ctx, allocationID)
	if err != nil || !exists {
		return errors.New("local Podman Workspace container is unavailable")
	}
	if status == "paused" {
		commandCtx, cancel := context.WithTimeout(ctx, d.stop)
		defer cancel()
		return d.pauseDevContainerContainers(commandCtx, allocationID)
	}
	if status != "running" {
		return errors.New("local Podman Workspace container is not running")
	}
	commandCtx, cancel := context.WithTimeout(ctx, d.stop)
	defer cancel()
	if err := d.pauseDevContainerContainers(commandCtx, allocationID); err != nil {
		return err
	}
	if _, err := d.run(commandCtx, "pause", d.containerName(allocationID)); err != nil {
		return errors.New("pause local Podman Workspace container")
	}
	return nil
}

func (d *LocalPodmanWorkspaceDriver) Resume(ctx context.Context, allocationID string, payload []byte) error {
	return d.EnsureRunning(ctx, allocationID, payload)
}

func (d *LocalPodmanWorkspaceDriver) Delete(ctx context.Context, allocationID string) error {
	if d == nil || ctx == nil || !localPodmanAllocationIDPattern.MatchString(allocationID) {
		return ErrSpecification
	}
	_, _, _, _, _, exists, err := d.inspect(ctx, allocationID)
	if err != nil {
		return err
	}
	if err := d.removeDevContainerContainers(ctx, allocationID); err != nil {
		return err
	}
	if exists {
		commandCtx, cancel := context.WithTimeout(ctx, d.stop)
		_, removeErr := d.run(commandCtx, "rm", "--force", d.containerName(allocationID))
		cancel()
		if removeErr != nil {
			return errors.New("remove local Podman Workspace container")
		}
	}
	statePath := filepath.Join(d.stateDir, allocationID)
	if info, err := os.Lstat(statePath); err == nil {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ok || stat.Uid != uint32(os.Getuid()) {
			return errors.New("local Podman Workspace state path is not an owned directory")
		}
		if err := os.RemoveAll(statePath); err != nil {
			return errors.New("remove local Podman Workspace data")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("inspect local Podman Workspace data")
	}
	return nil
}

func (d *LocalPodmanWorkspaceDriver) inspect(ctx context.Context, allocationID string) (string, string, string, string, string, bool, error) {
	name := d.containerName(allocationID)
	if _, err := d.run(ctx, "container", "exists", name); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", "", "", "", "", false, nil
		}
		return "", "", "", "", "", false, errors.New("query local Podman Workspace container")
	}
	output, err := d.run(ctx, "inspect", "--format", "{{json .Config.Labels}}|{{.State.Status}}", name)
	if err != nil {
		return "", "", "", "", "", false, errors.New("inspect local Podman Workspace container")
	}
	parts := strings.Split(strings.TrimSpace(string(output)), "|")
	if len(parts) != 2 {
		return "", "", "", "", "", false, errors.New("inspect local Podman Workspace container")
	}
	var labels map[string]string
	if json.Unmarshal([]byte(parts[0]), &labels) != nil || labels["io.hako.local-managed"] != "true" ||
		labels["io.hako.local-runtime"] != "podman" || labels["io.hako.workspace-container"] != "true" ||
		labels["io.hako.allocation-id"] != allocationID || !validLocalPodmanIdentity(labels["io.hako.tenant-id"]) ||
		!validLocalPodmanIdentity(labels["io.hako.workspace-id"]) || !validLocalPodmanImage(labels["io.hako.image"]) ||
		!validLocalPodmanCommandDigest(labels["io.hako.command-sha256"]) {
		return "", "", "", "", "", false, errors.New("local Podman container name is owned by another workload")
	}
	return strings.TrimSpace(parts[1]), labels["io.hako.image"], labels["io.hako.command-sha256"],
		labels["io.hako.tenant-id"], labels["io.hako.workspace-id"], true, nil
}

type localPodmanDevContainer struct {
	id     string
	status string
}

func (d *LocalPodmanWorkspaceDriver) devContainerIDs(ctx context.Context, allocationID string) ([]localPodmanDevContainer, error) {
	output, err := d.run(ctx, "ps", "--all", "--quiet",
		"--filter", "label=io.hako.local-managed=true",
		"--filter", "label=io.hako.local-runtime=podman",
		"--filter", "label=io.hako.devcontainer=true",
		"--filter", "label=io.hako.allocation-id="+allocationID)
	if err != nil {
		return nil, errors.New("list local Podman Dev Containers")
	}
	lines := strings.Fields(string(output))
	containers := make([]localPodmanDevContainer, 0, len(lines))
	for _, id := range lines {
		if !localPodmanContainerIDPattern.MatchString(id) {
			return nil, errors.New("Podman returned an invalid Dev Container ID")
		}
		inspected, err := d.run(ctx, "inspect", "--format", "{{json .Config.Labels}}|{{.State.Status}}", id)
		if err != nil {
			return nil, errors.New("inspect local Podman Dev Container")
		}
		parts := strings.Split(strings.TrimSpace(string(inspected)), "|")
		if len(parts) != 2 {
			return nil, errors.New("inspect local Podman Dev Container")
		}
		var labels map[string]string
		if json.Unmarshal([]byte(parts[0]), &labels) != nil || labels["io.hako.local-managed"] != "true" ||
			labels["io.hako.local-runtime"] != "podman" || labels["io.hako.devcontainer"] != "true" ||
			labels["io.hako.allocation-id"] != allocationID || !validLocalPodmanIdentity(labels["io.hako.tenant-id"]) ||
			!validLocalPodmanIdentity(labels["io.hako.workspace-id"]) {
			return nil, errors.New("local Podman Dev Container labels do not match its allocation")
		}
		status := strings.TrimSpace(parts[1])
		switch status {
		case "running", "paused", "created", "exited", "stopped":
		default:
			return nil, errors.New("local Podman Dev Container has an unsupported state")
		}
		containers = append(containers, localPodmanDevContainer{id: id, status: status})
	}
	return containers, nil
}

func (d *LocalPodmanWorkspaceDriver) pauseDevContainerContainers(ctx context.Context, allocationID string) error {
	containers, err := d.devContainerIDs(ctx, allocationID)
	if err != nil {
		return err
	}
	for _, container := range containers {
		if container.status != "running" {
			continue
		}
		if _, err := d.run(ctx, "pause", container.id); err != nil {
			return errors.New("pause local Podman Dev Container")
		}
	}
	return nil
}

func (d *LocalPodmanWorkspaceDriver) resumeDevContainerContainers(ctx context.Context, allocationID string) error {
	containers, err := d.devContainerIDs(ctx, allocationID)
	if err != nil {
		return err
	}
	for _, container := range containers {
		if container.status != "paused" {
			continue
		}
		if _, err := d.run(ctx, "unpause", container.id); err != nil {
			return errors.New("resume local Podman Dev Container")
		}
	}
	return nil
}

func (d *LocalPodmanWorkspaceDriver) removeDevContainerContainers(ctx context.Context, allocationID string) error {
	containers, err := d.devContainerIDs(ctx, allocationID)
	if err != nil {
		return err
	}
	for _, container := range containers {
		commandCtx, cancel := context.WithTimeout(ctx, d.stop)
		_, removeErr := d.run(commandCtx, "rm", "--force", container.id)
		cancel()
		if removeErr != nil {
			return errors.New("remove local Podman Dev Container")
		}
	}
	return nil
}

func (d *LocalPodmanWorkspaceDriver) ensureWorkspaceDirectory(allocationID string) error {
	allocationDir := filepath.Join(d.stateDir, allocationID)
	workspaceDir := filepath.Join(allocationDir, "workspace")
	if err := os.MkdirAll(workspaceDir, 0700); err != nil {
		return errors.New("create local Podman Workspace data directory")
	}
	for _, path := range []string{allocationDir, workspaceDir} {
		info, err := os.Lstat(path)
		stat, ok := func() (*syscall.Stat_t, bool) {
			if info == nil {
				return nil, false
			}
			value, valid := info.Sys().(*syscall.Stat_t)
			return value, valid
		}()
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 || !ok || stat.Uid != uint32(os.Getuid()) {
			return errors.New("local Podman Workspace data directory must be private and owned")
		}
	}
	return nil
}

func (d *LocalPodmanWorkspaceDriver) containerName(allocationID string) string {
	return "hako-local-" + allocationID
}

func (d *LocalPodmanWorkspaceDriver) run(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, d.binaryPath, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, errors.New("Podman command failed")
	}
	return output, nil
}

func decodeLocalPodmanWorkspaceLaunchSpec(payload []byte) (LocalPodmanWorkspaceLaunchSpec, error) {
	var spec LocalPodmanWorkspaceLaunchSpec
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&spec) != nil || !validLocalPodmanImage(spec.Image) || !validLocalPodmanCommand(spec.Command) ||
		!validLocalPodmanIdentity(string(spec.TenantID)) || !validLocalPodmanIdentity(string(spec.WorkspaceID)) {
		return LocalPodmanWorkspaceLaunchSpec{}, ErrSpecification
	}
	if decoder.Decode(new(any)) != io.EOF {
		return LocalPodmanWorkspaceLaunchSpec{}, ErrSpecification
	}
	return spec, nil
}

func validLocalPodmanIdentity(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validLocalPodmanCommand(command []string) bool {
	if len(command) > 32 {
		return false
	}
	for _, argument := range command {
		if argument == "" || len(argument) > 4096 || strings.ContainsRune(argument, '\x00') {
			return false
		}
	}
	return true
}

func localPodmanCommandDigest(command []string) string {
	encoded, _ := json.Marshal(command)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func validLocalPodmanCommandDigest(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func validLocalPodmanImage(image string) bool {
	if image == "" || len(image) > 255 || strings.TrimSpace(image) != image || strings.HasPrefix(image, "-") {
		return false
	}
	for _, r := range image {
		if r <= 0x20 || r == 0x7f || r == '\\' || r == '\'' || r == '"' || r == '`' || r == ';' || r == '$' || r == '&' || r == '|' {
			return false
		}
	}
	return true
}

var _ LocalMicroVMDriver = (*LocalPodmanWorkspaceDriver)(nil)
var _ LocalLaunchSpecResolver = (*PodmanLocalWorkspaceLaunchResolver)(nil)
