//go:build !windows

package tools

import (
	"context"
	"os/exec"
	"sync/atomic"
	"syscall"
)

// setProcessGroup puts the command in its own process group so a cancel can
// reap the whole tree.
//
// Without this, killing the shell leaves every child it spawned running: they
// inherited the stdout/stderr pipes, so the read side never sees EOF and the
// tool call hangs until its timeout instead of stopping.
//
// The returned pointer is set when the kill actually happens. exec calls Cancel
// only when the context ends, so reading it after Wait tells "our timeout killed
// this" apart from "the command finished on its own" — the context alone cannot,
// because a deadline that elapses after the shell exited says nothing about how
// the command ended.
func setProcessGroup(cmd *exec.Cmd) *atomic.Bool {
	var killed atomic.Bool
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Negative pid signals the group. ESRCH means it already exited, which
		// is not a cancellation failure — so it does not count as a kill either.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if err == syscall.ESRCH {
				return nil
			}
			return err
		}
		killed.Store(true)
		return nil
	}
	return &killed
}

// shellCmd builds the command that runs command through the POSIX shell.
//
// The interpreter is spelled out here (not resolved) because the tool's own
// spec declares "/bin/sh -c"; a different shell would make that description a
// lie. POSIX passes argv as an array, so there is no command-line re-escaping
// to worry about — the Windows side is the one that needs platform.CmdExeContext.
func shellCmd(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}
