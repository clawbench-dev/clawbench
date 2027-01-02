//go:build !windows

package providerusage

import (
	"os/exec"
	"syscall"
)

// configureCommand puts the command in its own process group so a timeout can
// kill the whole tree (shell + children), not only the shell itself.
func configureCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
