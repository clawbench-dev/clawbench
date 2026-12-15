//go:build windows

package upgrade

import (
	"os/exec"

	"clawbench/internal/platform"
)

// setCmdProcessGroup：Windows 上没有 Setpgid，但要把控制台窗口藏掉——
// 理由见 platform.HideWindow。
func setCmdProcessGroup(cmd *exec.Cmd) {
	platform.HideWindow(cmd)
}
