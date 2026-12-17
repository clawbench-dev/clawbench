//go:build windows

package mcp

import (
	"os/exec"
	"testing"
)

// TestSetProcessGroup_HidesConsoleWindow 钉住 Windows 上必须藏掉子进程的
// 控制台窗口。
//
// MCP 服务的输出全走 stdin/stdout 管道，那个黑窗口里什么也不会出现，只会
// 闪一下。HideWindow 只在 CreateProcess 那一步生效（STARTF_USESHOWWINDOW
// + SW_HIDE），不改任何行为。
func TestSetProcessGroup_HidesConsoleWindow(t *testing.T) {
	cmd := exec.Command("echo", "test")
	setProcessGroup(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr must be set so the console window can be hidden")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow must be true or Windows shows an empty console window for every MCP server")
	}
}
