//go:build windows

package platform

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCmdExeContext_PassesTheCommandLineVerbatim 钉住 issue #850 的形状。
//
// exec.CommandContext(ctx, "cmd", "/C", command) 把整条命令当成一个 argv，
// os/exec 再按 CommandLineToArgvW 规则把它拼回命令行：含空格的字符串被整体
// 加引号、内部引号前加反斜杠。cmd.exe 用的是另一套拆引号规则，那些转义不会
// 被还原，于是 `--prefix="C:\Users\Zhang San\…\npm"` 变成了带字面引号的目录
// 名，npm 的 mkdir 报 ENOENT。
//
// 所以这里必须是原样：SysProcAttr.CmdLine == `cmd.exe /C ` + 命令原文。
func TestCmdExeContext_PassesTheCommandLineVerbatim(t *testing.T) {
	command := `npm install -g pkg --prefix="C:\Users\Zhang San\AppData\Local\clawbench\npm"`

	cmd := CmdExeContext(context.Background(), command)

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr must be set: a nil one means the command line is built from Args and re-escaped")
	}
	if got, want := cmd.SysProcAttr.CmdLine, "cmd.exe /C "+command; got != want {
		t.Fatalf("CmdLine = %q, want %q (verbatim, no Go escaping)", got, want)
	}
	// Args 保持不动是刻意的：os/exec 只在 CmdLine 为空时才用 Args 拼命令行。
	// 清空 Args 会连带改掉 cmd.Args 里别人可能读的内容，这里只要求它没被改写。
	if len(cmd.Args) != 3 || cmd.Args[0] != "cmd" || cmd.Args[1] != "/C" || cmd.Args[2] != command {
		t.Fatalf("Args = %q, want [cmd /C <command>]", cmd.Args)
	}
}

// TestCmdExeContext_SurvivesHideWindow 确认与 platform.HideWindow 叠加不打架。
//
// 两个调用点都会先构造命令再藏窗口（也可能反过来）：CmdExeContext 只写
// CmdLine 字段，HideWindow 只在 SysProcAttr 为 nil 时新建它，任何顺序都不该
// 让对方丢设置。
func TestCmdExeContext_SurvivesHideWindow(t *testing.T) {
	command := "npm install -g pkg"

	after := CmdExeContext(context.Background(), command)
	HideWindow(after)
	if after.SysProcAttr.CmdLine != "cmd.exe /C "+command {
		t.Errorf("HideWindow must not clobber CmdLine, got %q", after.SysProcAttr.CmdLine)
	}
	if !after.SysProcAttr.HideWindow {
		t.Error("HideWindow must still take effect")
	}
}

// writeEchoArgs writes a batch file that prints its arguments the way npm.cmd
// does: `%*` is forwarded verbatim to node, which strips the quotes itself.
//
// It lives in a directory whose name contains a space on purpose: the whole bug
// only appears once a path with a space is quoted.
func writeEchoArgs(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Zhang San", "npm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "echoargs.cmd")
	body := "@echo off\r\necho raw=%*\r\necho one=%~1\r\necho two=%~2\r\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write echoargs.cmd: %v", err)
	}
	return path
}

// runCmdExe runs command through the helper under test and returns its output.
func runCmdExe(t *testing.T, command string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := CmdExeContext(ctx, command).CombinedOutput()
	if err != nil {
		t.Fatalf("command %q failed: %v\noutput: %s", command, err, out)
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n")
}

// TestCmdExeContext_RealCmdExe_QuotedPrefixPath 是 issue #850 要求的端到端：
// 真的起一个 cmd.exe，跑一个在带空格目录里的 .cmd，看它收到的参数。
//
// 这就是 npm 的路径：npm 在 Windows 上是 npm.cmd，`%*` 原样转发给 node，
// node 再按 CommandLineToArgvW 剥掉引号。所以 cmd 收到的必须是命令原文——
// 引号是真引号，不是 Go 转义出来的 `\"`（那样它们会变成路径的字面字符，
// npm 的 mkdir 于是对一个名字里带引号的目录报 ENOENT）。
func TestCmdExeContext_RealCmdExe_QuotedPrefixPath(t *testing.T) {
	batch := writeEchoArgs(t)
	prefix := `C:\Users\Zhang San\AppData\Local\clawbench\npm`

	command := `call "` + batch + `" --prefix="` + prefix + `"`
	out := runCmdExe(t, command)

	if strings.Contains(out, `\"`) {
		t.Fatalf("the command line was re-escaped by Go (found \\\"): the quotes became literal characters of the path (issue #850)\noutput:\n%s", out)
	}
	// %* 是逐字转发，所以这一行就是 cmd.exe 收到的命令行原文。
	if want := "raw=--prefix=\"" + prefix + "\"\n"; !strings.Contains(out, want) {
		t.Fatalf("cmd.exe must receive the command verbatim; want a line %q\noutput:\n%s", want, out)
	}
	// 引号还得真的被当成引号：`%~2` 取第二个参数并剥掉它自己的引号，结果必须
	// 是完整的路径——带空格、不带任何引号字符。这条钉住"引号是引号，不是路径
	// 里的字面字符"，也就是 npm 的 mkdir 当初失败的那一点。
	if want := "two=" + prefix + "\n"; !strings.Contains(out, want) {
		t.Fatalf("the quoted path must arrive as one argument with the quotes consumed; want a line %q\noutput:\n%s", want, out)
	}
}

// TestCmdExeContext_RealCmdExe_QuotesAreConsumed 钉住引号被 cmd 当真引号处理：
// 整个参数都被引号包住时，`%~1` 剥掉引号后剩下的必须是完整路径，一个引号
// 字符都不该留。
func TestCmdExeContext_RealCmdExe_QuotesAreConsumed(t *testing.T) {
	batch := writeEchoArgs(t)
	prefix := `C:\Users\Zhang San\AppData\Local\clawbench\npm`

	out := runCmdExe(t, `call "`+batch+`" "`+prefix+`"`)

	if want := "one=" + prefix + "\n"; !strings.Contains(out, want) {
		t.Fatalf("a quoted path must arrive as one argument with the quotes consumed; want a line %q\noutput:\n%s", want, out)
	}
	if strings.Contains(out, `\"`) {
		t.Fatalf("Go's escaping leaked into the command line (found \\\")\noutput:\n%s", out)
	}
}

// TestCmdExeContext_RealCmdExe_NoSpacePath 是不带空格的一例：这条路径上
// Go 的默认转义本来就不会加引号，所以它守的是"改成 CmdLine 之后普通命令
// 没被改坏"——命令、参数、退出码都照旧。
func TestCmdExeContext_RealCmdExe_NoSpacePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plain")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	batch := filepath.Join(dir, "echoargs.cmd")
	if err := os.WriteFile(batch, []byte("@echo off\r\necho raw=%*\r\n"), 0o644); err != nil {
		t.Fatalf("write echoargs.cmd: %v", err)
	}

	out := runCmdExe(t, `call "`+batch+`" --prefix=C:\clawbench\npm`)

	if want := "raw=--prefix=C:\\clawbench\\npm\n"; !strings.Contains(out, want) {
		t.Fatalf("want a line %q\noutput:\n%s", want, out)
	}
}

// TestCmdExeContext_RealCmdExe_ExitCodePropagates 确认命令没跑起来时错误能报出来
// ——把 CmdLine 换成自己的字符串以后，os/exec 的失败路径也得照旧。
func TestCmdExeContext_RealCmdExe_ExitCodePropagates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := CmdExeContext(ctx, "exit /b 3").Run(); err == nil {
		t.Fatal("a non-zero exit must surface as an error")
	}
}
