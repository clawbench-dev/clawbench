//go:build windows

package ai

import (
	"os/exec"
	"testing"
)

// TestSetProcessGroup_HidesConsoleWindow 钉住 Windows 上必须藏掉子进程的
// 控制台窗口。
//
// Windows 给每个"控制台程序"配一个黑窗口，而 ACP 子进程的输出全被管道接走，
// 那个窗口里什么也不会显示，只会闪一下。HideWindow 是唯一能压掉它的开关
// （CreateProcess 的 STARTF_USESHOWWINDOW + SW_HIDE）。
//
// 与 Unix 侧 TestSetProcessGroup_DetachesControllingTerminal 对齐：那边钉的是
// "脱离控制终端"，这边钉的是"不显示控制台窗口"——同一件事在两个平台上
// 的两种表现。
func TestSetProcessGroup_HidesConsoleWindow(t *testing.T) {
	cmd := exec.Command("echo", "test")
	setProcessGroup(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr must be set so the console window can be hidden")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow must be true or Windows shows an empty console window for every spawn")
	}
}
