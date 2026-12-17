//go:build windows

package service

import (
	"os/exec"

	"clawbench/internal/platform"
)

// setCmdProcessGroup 在 Windows 上没有 Setpgid 可用，但必须把控制台窗口
// 藏掉——理由见 platform.HideWindow。
func setCmdProcessGroup(cmd *exec.Cmd) {
	platform.HideWindow(cmd)
}
