//go:build windows

package providerusage

import "os/exec"

// configureCommand is a no-op on Windows; CommandContext kills the process.
func configureCommand(cmd *exec.Cmd) {}
