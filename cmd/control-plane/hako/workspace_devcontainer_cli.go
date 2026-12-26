package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type localPodmanWorkspace struct {
	allocationID string
	workspaceDir string
	status       string
}

func runWorkspaceDevContainerCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil || stderr == nil {
		return 2
	}
	if ctx == nil {
		_, _ = fmt.Fprintln(stderr, "hako devcontainer: command context is required")
		return 2
	}
	if len(args) == 0 {
		return writeWorkspaceDevContainerUsage(stderr)
	}
	action := args[0]
	if action != "up" && action != "exec" && action != "stop" && action != "down" {
		_, _ = fmt.Fprintf(stderr, "hako devcontainer: unsupported action %q\n", action)
		return writeWorkspaceDevContainerUsage(stderr)
	}
	if len(args) < 4 {
		return writeWorkspaceDevContainerUsage(stderr)
	}
	tenantID, workspaceID, projectArg := args[1], args[2], args[3]
	if !validCopyID(tenantID) || !validCopyID(workspaceID) {
		_, _ = fmt.Fprintln(stderr, "hako devcontainer: valid Tenant and Workspace IDs are required")
		return 2
	}
	var command []string
	switch action {
	case "up":
		if len(args) != 4 {
			return writeWorkspaceDevContainerUsage(stderr)
		}
	case "exec":
		if len(args) < 6 || args[4] != "--" || args[5] == "" {
			return writeWorkspaceDevContainerUsage(stderr)
		}
		command = append([]string(nil), args[5:]...)
	case "stop", "down":
		if len(args) != 4 {
			return writeWorkspaceDevContainerUsage(stderr)
		}
	}

	workspace, err := getWorkspace(tenantID, workspaceID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hako devcontainer: get Workspace: %v\n", err)
		return 1
	}
	if workspace.Workspace.TenantID != tenantID || workspace.Workspace.ID != workspaceID || workspace.Status.ObservedState != "running" {
		_, _ = fmt.Fprintln(stderr, "hako devcontainer: Workspace must be running and belong to the requested Tenant")
		return 1
	}

	podmanBinary := strings.TrimSpace(os.Getenv("HAKO_LOCAL_PODMAN_BINARY"))
	if podmanBinary == "" {
		podmanBinary = "podman"
	}
	devContainerBinary := strings.TrimSpace(os.Getenv("HAKO_DEVCONTAINER_CLI_BINARY"))
	if devContainerBinary == "" {
		devContainerBinary = "devcontainer"
	}
	localWorkspace, err := findLocalPodmanWorkspace(ctx, podmanBinary, tenantID, workspaceID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "hako devcontainer: %v\n", err)
		return 1
	}
	if localWorkspace.status != "running" {
		_, _ = fmt.Fprintln(stderr, "hako devcontainer: start the local Podman Workspace first")
		return 1
	}

	projectName := projectArg
	if action == "up" {
		projectPath, err := filepath.Abs(projectArg)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "hako devcontainer: project directory is invalid")
			return 1
		}
		projectPath, err = filepath.EvalSymlinks(projectPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "hako devcontainer: resolve project directory: %v\n", err)
			return 1
		}
		projectInfo, err := os.Stat(projectPath)
		if err != nil || !projectInfo.IsDir() {
			_, _ = fmt.Fprintln(stderr, "hako devcontainer: project path must be a directory")
			return 2
		}
		projectName = filepath.Base(projectPath)
		if !validWorkspaceProjectName(projectName) {
			_, _ = fmt.Fprintln(stderr, "hako devcontainer: project directory name is invalid")
			return 2
		}
		projectDirectory := filepath.Join(localWorkspace.workspaceDir, projectName)
		if info, err := os.Lstat(projectDirectory); errors.Is(err, os.ErrNotExist) {
			if err := runWorkspaceHostCommand(ctx, "cp", []string{"-a", "--", projectPath, projectDirectory}, stdin, stdout, stderr); err != nil {
				return workspaceDevContainerCommandExitCode(err, stderr, "copy project into Workspace")
			}
		} else if err != nil {
			_, _ = fmt.Fprintf(stderr, "hako devcontainer: inspect project destination: %v\n", err)
			return 1
		} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			_, _ = fmt.Fprintln(stderr, "hako devcontainer: project destination exists and is not a directory")
			return 1
		}
		if !hasDevContainerConfig(projectDirectory) {
			_, _ = fmt.Fprintln(stderr, "hako devcontainer: project must contain .devcontainer/devcontainer.json or .devcontainer.json")
			return 2
		}
	}
	if !validWorkspaceProjectName(projectName) {
		_, _ = fmt.Fprintln(stderr, "hako devcontainer: project name must be a single directory name")
		return 2
	}
	projectDirectory := filepath.Join(localWorkspace.workspaceDir, projectName)
	if info, err := os.Stat(projectDirectory); err != nil || !info.IsDir() {
		_, _ = fmt.Fprintf(stderr, "hako devcontainer: project %q does not exist in the Workspace; run hako devcontainer up first\n", projectName)
		return 1
	}

	baseArgs := []string{"--docker-path", podmanBinary, "--workspace-folder", projectDirectory}
	var devContainerArgs []string
	switch action {
	case "up":
		devContainerArgs = []string{"up"}
		devContainerArgs = append(devContainerArgs, baseArgs...)
		devContainerArgs = append(devContainerArgs,
			"--id-label", "io.hako.local-managed=true",
			"--id-label", "io.hako.local-runtime=podman",
			"--id-label", "io.hako.devcontainer=true",
			"--id-label", "io.hako.allocation-id="+localWorkspace.allocationID,
			"--id-label", "io.hako.tenant-id="+tenantID,
			"--id-label", "io.hako.workspace-id="+workspaceID)
	case "exec":
		devContainerArgs = append([]string{"exec"}, baseArgs...)
		devContainerArgs = append(devContainerArgs, "--")
		devContainerArgs = append(devContainerArgs, command...)
	case "stop", "down":
		devContainerArgs = append([]string{action}, baseArgs...)
	}
	_, _ = fmt.Fprintf(stderr, "Using Podman Dev Container project %s\n", projectDirectory)
	commandResult := runWorkspaceHostCommand(ctx, devContainerBinary, devContainerArgs, stdin, stdout, stderr)
	if commandResult == nil {
		return 0
	}
	return workspaceDevContainerCommandExitCode(commandResult, stderr, "run Dev Container CLI")
}

func findLocalPodmanWorkspace(ctx context.Context, podmanBinary, tenantID, workspaceID string) (localPodmanWorkspace, error) {
	output, err := exec.CommandContext(ctx, podmanBinary, "ps", "--all", "--quiet",
		"--filter", "label=io.hako.local-managed=true",
		"--filter", "label=io.hako.local-runtime=podman",
		"--filter", "label=io.hako.workspace-container=true",
		"--filter", "label=io.hako.tenant-id="+tenantID,
		"--filter", "label=io.hako.workspace-id="+workspaceID).CombinedOutput()
	if err != nil {
		return localPodmanWorkspace{}, fmt.Errorf("list local Podman Workspaces: %w", err)
	}
	ids := strings.Fields(string(output))
	if len(ids) != 1 || !validPodmanContainerID(ids[0]) {
		return localPodmanWorkspace{}, errors.New("expected exactly one local Podman Workspace matching the Tenant and Workspace IDs")
	}
	inspected, err := exec.CommandContext(ctx, podmanBinary, "inspect", "--format", "{{json .Config.Labels}}|{{.State.Status}}", ids[0]).CombinedOutput()
	if err != nil {
		return localPodmanWorkspace{}, fmt.Errorf("inspect local Podman Workspace: %w", err)
	}
	parts := strings.Split(strings.TrimSpace(string(inspected)), "|")
	if len(parts) != 2 {
		return localPodmanWorkspace{}, errors.New("local Podman Workspace inspection returned an invalid response")
	}
	var labels map[string]string
	if json.Unmarshal([]byte(parts[0]), &labels) != nil || labels["io.hako.local-managed"] != "true" ||
		labels["io.hako.local-runtime"] != "podman" || labels["io.hako.workspace-container"] != "true" ||
		labels["io.hako.tenant-id"] != tenantID || labels["io.hako.workspace-id"] != workspaceID ||
		!validLocalPodmanAllocationID(labels["io.hako.allocation-id"]) {
		return localPodmanWorkspace{}, errors.New("local Podman Workspace labels do not match the requested identity")
	}
	mountOutput, err := exec.CommandContext(ctx, podmanBinary, "inspect", "--format",
		"{{range .Mounts}}{{if eq .Destination \"/workspace\"}}{{.Source}}{{end}}{{end}}", ids[0]).CombinedOutput()
	if err != nil {
		return localPodmanWorkspace{}, fmt.Errorf("inspect local Podman Workspace mount: %w", err)
	}
	mountSource := strings.TrimSpace(string(mountOutput))
	if !filepath.IsAbs(mountSource) {
		return localPodmanWorkspace{}, errors.New("local Podman Workspace has no absolute /workspace mount")
	}
	mountSource, err = filepath.EvalSymlinks(mountSource)
	if err != nil {
		return localPodmanWorkspace{}, errors.New("local Podman Workspace mount path is unavailable")
	}
	info, err := os.Stat(mountSource)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return localPodmanWorkspace{}, errors.New("local Podman Workspace mount is not a directory")
	}
	return localPodmanWorkspace{allocationID: labels["io.hako.allocation-id"], workspaceDir: mountSource, status: strings.TrimSpace(parts[1])}, nil
}

func runWorkspaceHostCommand(ctx context.Context, binary string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	command := exec.CommandContext(ctx, binary, args...)
	command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
	return command.Run()
}

func workspaceDevContainerCommandExitCode(err error, stderr io.Writer, description string) int {
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return exitError.ExitCode()
	}
	_, _ = fmt.Fprintf(stderr, "hako devcontainer: %s: %v\n", description, err)
	return 1
}

func validWorkspaceProjectName(value string) bool {
	return value != "" && value != "." && value != ".." && filepath.Base(value) == value && !strings.ContainsAny(value, "/\\\x00\r\n")
}

func hasDevContainerConfig(projectDirectory string) bool {
	for _, candidate := range []string{
		filepath.Join(projectDirectory, ".devcontainer", "devcontainer.json"),
		filepath.Join(projectDirectory, ".devcontainer.json"),
	} {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func validPodmanContainerID(value string) bool {
	if len(value) < 12 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func validLocalPodmanAllocationID(value string) bool {
	if len(value) != 36 || !strings.HasPrefix(value, "pod_") {
		return false
	}
	for _, r := range value[4:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func writeWorkspaceDevContainerUsage(output io.Writer) int {
	_, _ = fmt.Fprintln(output, "usage: hako devcontainer up <tenant-id> <workspace-id> <local-project-directory>")
	_, _ = fmt.Fprintln(output, "       hako devcontainer exec <tenant-id> <workspace-id> <project-name> -- <command> [args...]")
	_, _ = fmt.Fprintln(output, "       hako devcontainer stop|down <tenant-id> <workspace-id> <project-name>")
	return 2
}
