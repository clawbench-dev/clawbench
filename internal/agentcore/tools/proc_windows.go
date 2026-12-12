//go:build windows

package tools

import (
	"os/exec"
	"sync/atomic"
)

// setProcessGroup is a no-op on Windows: there is no process group to signal,
// and exec.CommandContext already terminates the process on context cancel.
// Child processes it spawned may survive — a documented limitation, not a
// silent one (see the bash tool's docs).
//
// The returned flag is still recorded so the caller's outcome classification is
// the same on every platform: what exec kills here is the shell alone.
func setProcessGroup(cmd *exec.Cmd) *atomic.Bool {
	var killed atomic.Bool
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := cmd.Process.Kill(); err != nil {
			return err
		}
		killed.Store(true)
		return nil
	}
	return &killed
}

// shellCommand returns the interpreter and its "run this string" flag.
func shellCommand() (string, string) {
	return "cmd.exe", "/C"
}
