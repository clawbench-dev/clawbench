//go:build windows

package upgrade

import "os/exec"

func setCmdProcessGroup(_ *exec.Cmd) {
	// No Setpgid on Windows
}
