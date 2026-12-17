//go:build windows

package ai

import "os/exec"

// resolveTermuxCommand is a no-op on Windows: Termux does not exist there and
// Windows has no shebang. rewritten is always false, so the caller keeps the
// path exec.Command resolved.
func resolveTermuxCommand(name string, args, env []string) (string, []string, bool) {
	return name, args, false
}

// applyTermuxCommand is a no-op on Windows (see resolveTermuxCommand).
func applyTermuxCommand(cmd *exec.Cmd, name string, args, env []string) {}
