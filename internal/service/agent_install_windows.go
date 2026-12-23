package service

import (
	"context"
	"os/exec"
	"syscall"

	"clawbench/internal/platform"
)

func agentInstallShellCommand(ctx context.Context, command string) *exec.Cmd {
	if shell := platform.ResolveLoginShell(); shell != "" {
		return exec.CommandContext(ctx, shell, "-c", command)
	}

	cmd := exec.CommandContext(ctx, "cmd", "/D", "/S", "/C", command)
	// Go's default Windows argument escaping adds backslashes before quotes,
	// which cmd.exe forwards as literal characters through npm.cmd (issue #850).
	// /S removes the outer pair of quotes, leaving the shell command intact.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /D /S /C "` + command + `"`}
	return cmd
}
