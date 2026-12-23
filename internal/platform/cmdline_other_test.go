//go:build !windows

package platform

import (
	"context"
	"testing"
)

// TestCmdExeContext_NonWindowsShape 钉住非 Windows 侧的形状。
//
// 这里的实现是编译对齐用的回退（POSIX 的调用点都走 shell -c，走不到 cmd.exe），
// 但它必须是"三个 argv 的 cmd /C <命令>"：哪天有人在非 Windows 上真的调它，
// 行为要跟 Windows 版一致，而不是悄悄换了个解释器。
//
// Windows 侧真正要守的是 SysProcAttr.CmdLine 原样传递（issue #850），那条
// 断言在 cmdline_windows_test.go 里，只能在 Windows 上跑。
func TestCmdExeContext_NonWindowsShape(t *testing.T) {
	cmd := CmdExeContext(context.Background(), `npm install -g pkg --prefix="C:\Users\Zhang San\npm"`)
	if cmd == nil {
		t.Fatal("CmdExeContext must return a command")
	}
	want := []string{"cmd", "/C", `npm install -g pkg --prefix="C:\Users\Zhang San\npm"`}
	if len(cmd.Args) != len(want) {
		t.Fatalf("Args = %q, want %q", cmd.Args, want)
	}
	for i := range want {
		if cmd.Args[i] != want[i] {
			t.Fatalf("Args[%d] = %q, want %q", i, cmd.Args[i], want[i])
		}
	}
	// 命令原文必须是一个整体 argv，不能被拆成多个参数。
	if cmd.Args[2] != want[2] {
		t.Fatalf("the command must stay one argv element, got %q", cmd.Args[2])
	}
}
