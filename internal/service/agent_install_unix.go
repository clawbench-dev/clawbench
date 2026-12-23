//go:build !windows

package service

import (
	"context"
	"os/exec"

	"clawbench/internal/platform"
)

func agentInstallShellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, platform.ResolveLoginShell(), "-c", command)
}
