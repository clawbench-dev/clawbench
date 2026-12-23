//go:build windows

package tools

import (
	"context"
	"testing"
)

// TestShellCmd_PassesTheCommandLineVerbatim 钉住 bash 工具在 Windows 上的
// 命令行传递方式（issue #850）。
//
// BashTool 的默认构造是 exec.CommandContext(ctx, "cmd.exe", "/C", command)，
// 那会把整条命令当成一个 argv 再按 CommandLineToArgvW 规则重新转义——cmd.exe
// 不认这套规则，命令里的引号就成了路径的字面字符。shellCmd 因此改走
// platform.CmdExeContext，让命令行原样进 SysProcAttr.CmdLine。
func TestShellCmd_PassesTheCommandLineVerbatim(t *testing.T) {
	command := `npm install -g pkg --prefix="C:\Users\Zhang San\npm"`

	cmd := shellCmd(context.Background(), command)

	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CmdLine == "" {
		t.Fatal("the command line must be handed over in SysProcAttr.CmdLine, or Go re-escapes it")
	}
	if got, want := cmd.SysProcAttr.CmdLine, "cmd.exe /C "+command; got != want {
		t.Fatalf("CmdLine = %q, want %q", got, want)
	}
}

// TestShellCmd_KeepsHideWindow 确认 setProcessGroup 里的 HideWindow 与
// shellCmd 叠加不打架：先构造再藏窗口，两个设置都要在。
func TestShellCmd_KeepsHideWindow(t *testing.T) {
	command := "echo hi"

	cmd := shellCmd(context.Background(), command)
	setProcessGroup(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr must be set")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("setProcessGroup must still hide the console window")
	}
	if got, want := cmd.SysProcAttr.CmdLine, "cmd.exe /C "+command; got != want {
		t.Errorf("HideWindow must not clobber CmdLine: got %q, want %q", got, want)
	}
}
