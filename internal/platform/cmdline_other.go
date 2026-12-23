//go:build !windows

// Package platform provides cross-platform utility functions.
package platform

import (
	"context"
	"os/exec"
)

// CmdExeContext 是 Windows 上"把整条命令原样交给 cmd.exe /C"的构造器（见
// cmdline_windows.go 里对 issue #850 的说明）。
//
// POSIX 没有 cmd.exe，也没有"命令行被二次转义"这个问题（参数本来就是 argv
// 数组），所以这里的调用点全部走 shell -c，走不到这个分支。保留同名函数只为
// 让调用方不必写平台分支、并让 Windows 那套构造在两端都能编译对齐。
func CmdExeContext(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "cmd", "/C", command)
}
