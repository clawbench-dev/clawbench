//go:build windows

package service

import "os/exec"

func setCmdProcessGroup(cmd *exec.Cmd) {}
