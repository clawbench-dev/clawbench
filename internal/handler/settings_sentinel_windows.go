//go:build windows

package handler

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"

	"clawbench/internal/platform"
	"clawbench/internal/upgrade"
)

func launchSentinel() (*exec.Cmd, error) {
	// See settings_sentinel_unix.go: ResolveRestartBinary falls back to the
	// command on PATH when the recorded path was deleted by a package manager
	// reinstall, which is the only surviving route in that case.
	exe, err := upgrade.ResolveRestartBinary()
	if err != nil {
		return nil, fmt.Errorf("failed to get executable path: %w", err)
	}
	// cmd.exe does NOT honour single quotes — `cmd /c 'C:\x\clawbench.exe'`
	// fails with "is not recognized". The POSIX shellQuote used by the Unix
	// sentinel therefore cannot be reused here: quoting the ARGS with it (the
	// original bug) did not fail loudly, it delivered `'--port'` as a literal
	// token so every flag comparison in cmd/server/main.go missed and the new
	// process came up on the default port and default data directory.
	// buildWindowsSentinelScript applies the CommandLineToArgvW rules instead;
	// see settings_winarg.go for why they live outside the build tag.
	sentinelScript := buildWindowsSentinelScript(exe, os.Args[1:], os.Getpid())
	// 命令行经 SysProcAttr.CmdLine 原样交给 cmd.exe：默认的 exec.Command 会把
	// 整段脚本当成一个 argv 再按 CommandLineToArgvW 规则转义，cmd.exe 不认那套
	// 规则，脚本里的引号就成了字面字符（issue #850）。
	// Background：哨兵是脱离本次请求的后台进程，不随任何请求取消。
	cmd := platform.CmdExeContext(context.Background(), sentinelScript)

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	// 重启哨兵是后台跑的，那个控制台窗口没有任何内容可看。
	platform.HideWindow(cmd)

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start sentinel process: %w", err)
	}

	slog.Info("sentinel process started", "pid", cmd.Process.Pid, "parent_pid", os.Getpid())
	return cmd, nil
}
