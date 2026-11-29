//go:build windows

package apphost

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// setProcessGroup 在 Windows 上不需要额外设置：taskkill /T 会按父子关系
// 递归终止整棵树。
func setProcessGroup(_ *exec.Cmd) {}

// killProcessGroup 杀掉进程树。proc.Kill() 只杀父进程，子进程会变成孤儿并
// 继续占着端口和管道，所以必须走 taskkill /T /F。
//
// taskkill 带超时：它会等每个被杀进程的退出，遇到不响应的进程可以挂很久。
// 调用方在 launch 的 goroutine 里（健康检查失败路径），卡在这里会让这一轮
// 启动永远不结束，等 Start 的人跟着一起挂。
func killProcessGroup(proc *os.Process) {
	if proc == nil || proc.Pid <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(proc.Pid), "/T", "/F").Run()
	_ = proc.Kill()
}
