//go:build windows

package mcp

import (
	"os"
	"os/exec"
	"strconv"

	"clawbench/internal/platform"
)

// setProcessGroup 在 Windows 上不建进程组：taskkill /T 会按父子关系递归终止
// 整棵树；但它必须把控制台窗口藏掉——理由见 platform.HideWindow。
func setProcessGroup(cmd *exec.Cmd) {
	platform.HideWindow(cmd)
}

// killProcessGroup terminates proc and every descendant.
//
// proc.Kill() alone leaves children orphaned and holding the inherited pipes,
// which keeps cmd.Wait() blocked — the same hang the Unix process-group kill
// prevents.
func killProcessGroup(proc *os.Process) {
	if proc == nil || proc.Pid <= 0 {
		return
	}
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(proc.Pid), "/T", "/F")
	platform.HideWindow(cmd)
	_ = cmd.Run()
	_ = proc.Kill()
}
