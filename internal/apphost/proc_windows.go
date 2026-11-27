//go:build windows

package apphost

import (
	"os"
	"os/exec"
	"strconv"
)

// setProcessGroup 在 Windows 上不需要额外设置：taskkill /T 会按父子关系
// 递归终止整棵树。
func setProcessGroup(_ *exec.Cmd) {}

// killProcessGroup 杀掉进程树。proc.Kill() 只杀父进程，子进程会变成孤儿并
// 继续占着端口和管道，所以必须走 taskkill /T /F。
func killProcessGroup(proc *os.Process) {
	if proc == nil || proc.Pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(proc.Pid), "/T", "/F").Run()
	_ = proc.Kill()
}
