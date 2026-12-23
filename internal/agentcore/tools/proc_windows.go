//go:build windows

package tools

import (
	"context"
	"os/exec"
	"sync/atomic"

	"clawbench/internal/platform"
)

// setProcessGroup 在 Windows 上不建进程组：没有进程组可发信号，且
// exec.CommandContext 在取消时本来就会终止进程。它启动的子进程可能活下来
// ——这是有记录的局限，不是静默的（见 bash 工具的文档）。
//
// 顺带把控制台窗口藏掉——理由见 platform.HideWindow。
//
// 返回的标记照样记录下来，调用方的结果分类在平台上保持一致：这里杀掉的是
// shell 本身。
func setProcessGroup(cmd *exec.Cmd) *atomic.Bool {
	platform.HideWindow(cmd)

	var killed atomic.Bool
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := cmd.Process.Kill(); err != nil {
			return err
		}
		killed.Store(true)
		return nil
	}
	return &killed
}

// shellCmd 构造"用平台 shell 跑一段命令字符串"的命令。
//
// Windows 上走 platform.CmdExeContext：命令行经 SysProcAttr.CmdLine 原样
// 交给 cmd.exe。默认的 exec.CommandContext(ctx, "cmd.exe", "/C", command)
// 会按 CommandLineToArgvW 规则重新转义整个字符串，而 cmd.exe 不认那套规则
// ——带引号的路径会变成带字面引号的目录名（issue #850）。
//
// setProcessGroup 里的 HideWindow 与它叠加没问题：这里只设 SysProcAttr.CmdLine，
// HideWindow 只在 SysProcAttr 为 nil 时新建，两边都不覆盖对方。
func shellCmd(ctx context.Context, command string) *exec.Cmd {
	return platform.CmdExeContext(ctx, command)
}
