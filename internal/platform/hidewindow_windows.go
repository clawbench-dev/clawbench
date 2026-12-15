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
// 不改进程行为、不改输出、不改退出码。它决定的是这个子进程自己的控制台
// 窗口是否显示，而不是所有后代进程的可见性：`cmd /C ...` 这类包装层里的
// 内层程序若自己新开控制台（CMD 的 start、AllocConsole 等）仍可能弹窗。
//
// 非 Windows 平台是空操作：POSIX 没有这个概念，调用前后完全一致。
//
// 注意：对 `cmd /C ...` 这类包装层要连同 cmd 进程一起设——cmd.exe 启动的
// 内层控制台程序默认继承它的控制台，隐藏 cmd 的控制台后它们也跟着不显示；
// 但内层程序自己新开的控制台（如 cmd 的 start 命令、AllocConsole）不在其列。
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
