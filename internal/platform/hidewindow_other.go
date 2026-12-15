//go:build !windows

// Package platform provides cross-platform utility functions.
package platform

import "os/exec"

// HideWindow 是 Windows 上"不显示子进程控制台窗口"的开关。
//
// POSIX 没有这个概念（Linux / macOS 的进程本来就没有"控制台窗口"），所以
// 这里是空操作：调用前后完全一致。
//
// 保留同名函数让调用点不必写平台分支——所有启动外部程序的地方都无条件调
// 它，Windows 上生效，其他平台无声跳过。
func HideWindow(*exec.Cmd) {}
