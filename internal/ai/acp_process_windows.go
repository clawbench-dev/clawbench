//go:build windows

package ai

import (
	"os"
	"os/exec"
	"strconv"

	"clawbench/internal/platform"
)

// setProcessGroup is a no-op on Windows. POSIX process groups don't exist;
// taskkill /T is used instead to kill the entire process tree.
//
// 顺带把子进程的控制台窗口藏掉——理由见 platform.HideWindow。
func setProcessGroup(cmd *exec.Cmd) {
	platform.HideWindow(cmd)
}

// killProcessGroup kills the entire process tree rooted at the given process.
// On Windows, proc.Kill() only terminates the parent process, leaving child
// processes (e.g. npx → node → claude) orphaned and leaking memory.
// taskkill /T /F recursively kills the entire tree, matching the behavior of
// the Unix killProcessGroup which sends SIGKILL to the process group.
func killProcessGroup(proc *os.Process) {
	if proc.Pid > 0 {
		// taskkill /T: kill the specified process and all child processes
		// taskkill /F: force terminate
		cmd := exec.Command("taskkill", "/PID", strconv.Itoa(proc.Pid), "/T", "/F")
		platform.HideWindow(cmd)
		_ = cmd.Run()
	}
	_ = proc.Kill()
}
