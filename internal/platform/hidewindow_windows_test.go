//go:build windows

package platform

import (
	"os/exec"
	"syscall"
	"testing"
)

// TestHideWindow_SetsHideFlag 钉住 Windows 上"藏掉子进程控制台窗口"这个开关。
//
// Windows 给每个"控制台程序"配一个黑窗口，而 ClawBench 启动的子进程（ACP
// 智能体、Bash 工具、git、ffmpeg、npm…）输出要么走管道要么写日志，那个窗口
// 里什么也不会显示——用户看到的就是"凭空闪一下黑框"。
//
// HideWindow 是唯一能压掉它的开关（CreateProcess 的 STARTF_USESHOWWINDOW +
// SW_HIDE），并且必须顺带建好 SysProcAttr——调用方传入的 cmd 通常是刚构造
// 好的、SysProcAttr 还是 nil。
func TestHideWindow_SetsHideFlag(t *testing.T) {
	cmd := exec.Command("echo", "test")
	HideWindow(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr must be created: a nil one means the flag never reaches CreateProcess")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow must be true or Windows shows an empty console window for every spawn")
	}
}

// TestHideWindow_KeepsExistingSysProcAttr 钉住别把调用方已有的设置丢掉。
//
// 有的调用点先设了别的 SysProcAttr 字段（进程组、token 之类），再调
// HideWindow；直接覆盖整个结构会让那些设置静默失效。
func TestHideWindow_KeepsExistingSysProcAttr(t *testing.T) {
	cmd := exec.Command("echo", "test")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	HideWindow(cmd)

	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow must be true")
	}
	if cmd.SysProcAttr.CreationFlags != syscall.CREATE_NEW_PROCESS_GROUP {
		t.Error("an existing CreationFlags value must survive HideWindow")
	}
}

// TestHideWindow_NilCmd 确认传 nil 不会 panic：调用点分布很广，某个分支
// 上 cmd 为 nil 时不该把整个进程带崩。
func TestHideWindow_NilCmd(t *testing.T) {
	HideWindow(nil)
}
