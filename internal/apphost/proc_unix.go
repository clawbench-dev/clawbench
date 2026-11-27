//go:build !windows

package apphost

import (
	"os"
	"os/exec"
	"syscall"
)

// setProcessGroup 让命令跑在自己的进程组里，停止时能连子进程一起收掉。
//
// 做法与 internal/service/task_script.go 一致：应用常用 shell 脚本包一层，
// 只杀组长会把真正的服务进程留在后台占着端口。
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killProcessGroup 杀掉整个进程组。
func killProcessGroup(proc *os.Process) {
	if proc == nil || proc.Pid <= 0 {
		return
	}
	_ = syscall.Kill(-proc.Pid, syscall.SIGKILL)
	_ = proc.Kill()
}
