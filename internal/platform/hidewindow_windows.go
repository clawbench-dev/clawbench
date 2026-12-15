// Package platform provides cross-platform utility functions.
package platform

import (
	"os/exec"
	"syscall"
)

// HideWindow 让子进程的控制台窗口不显示。
//
// 为什么需要它：Windows 给每个"控制台程序"配一个黑窗口。ClawBench 启动的
// 绝大部分子进程（ACP 智能体、Bash 工具、git、ffmpeg、npm、node 探测…）
// 都是控制台程序，而它们的输出要么被管道接走、要么被写进日志，那个窗口里
// 什么也不会显示——对用户来说就是"凭空闪一下黑框"。
//
// 只设一个启动参数（CreateProcess 的 STARTF_USESHOWWINDOW + SW_HIDE），
// 不改进程行为、不改输出、不改退出码。Windows 上子进程是否可见只由这一个
// 参数决定。
//
// 非 Windows 平台是空操作：POSIX 没有这个概念，调用前后完全一致。
//
// 注意：对 `cmd /C ...` 这类包装层要连同 cmd 进程一起设——cmd.exe 自己也会
// 给它启动的程序开控制台窗口。
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
