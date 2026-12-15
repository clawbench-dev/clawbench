//go:build !windows

package platform

import (
	"os/exec"
	"syscall"
	"testing"
)

// TestHideWindow_IsNoopOnNonWindows 钉住 Linux / macOS 上这个函数什么都不做。
//
// POSIX 没有"控制台窗口"这个概念，所以 HideWindow 必须是空操作：调用前后
// SysProcAttr 保持原样（包括为 nil）。这一条也是"改这个不影响 Linux"的
// 机器可验证版本。
func TestHideWindow_IsNoopOnNonWindows(t *testing.T) {
	cmd := exec.Command("echo", "test")
	HideWindow(cmd)

	if cmd.SysProcAttr != nil {
		t.Error("HideWindow must not touch SysProcAttr on non-Windows")
	}
}

// TestHideWindow_PreservesExistingSysProcAttr 确认已有的进程组设置不受影响。
func TestHideWindow_PreservesExistingSysProcAttr(t *testing.T) {
	cmd := exec.Command("echo", "test")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	HideWindow(cmd)

	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Error("an existing Setpgid setting must survive HideWindow")
	}
}

// TestHideWindow_NilCmd 确认传 nil 不会 panic。
func TestHideWindow_NilCmd(t *testing.T) {
	HideWindow(nil)
}
