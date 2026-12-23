//go:build windows

// Package platform provides cross-platform utility functions.
package platform

import (
	"context"
	"os/exec"
	"syscall"
)

// CmdExeContext returns the *exec.Cmd that runs command through `cmd.exe /C`.
//
// Why the command line is handed over verbatim instead of going through Go's
// default argument escaping (issue #850, and the #802 fix it defeated):
//
// exec.CommandContext(ctx, "cmd", "/C", command) passes the WHOLE command as a
// single argv element. On Windows, os/exec then re-joins Args into one command
// line with the CommandLineToArgvW escaping rules, which quote a string that
// contains spaces and backslash-escape every quote inside it. cmd.exe (and
// therefore every batch file it runs, npm.cmd included) uses a DIFFERENT
// unquoting algorithm, so those escapes are not undone: a home directory with a
// space turned
//
//	npm install -g pkg --prefix="C:\Users\Zhang San\AppData\Local\clawbench\npm"
//
// into a command line carrying `--prefix=\"C:\Users\Zhang San\…\"`, cmd.exe kept
// the quotes as part of the path, and mkdir failed with ENOENT on a directory
// literally named `"C:\Users\Zhang San\…"`. The #802 fix (the single-token
// `--prefix=<path>` form) could not help: the corruption happened one layer
// below it.
//
// os/exec's own documentation names this case: "Notable exceptions are
// msiexec.exe and cmd.exe (and thus, all batch files), which have a different
// unquoting algorithm. In these or other similar cases, you can do the quoting
// yourself and provide the full command line in SysProcAttr.CmdLine, leaving
// Args empty."
//
// So: CmdLine carries `cmd.exe /C <command>` byte for byte, and the caller's
// quoting survives untouched. Args is left alone on purpose — os/exec builds the
// command line from Args only when CmdLine is empty, so nothing re-escapes it.
//
// Safe to combine with HideWindow in either order: this function only sets the
// CmdLine field, and HideWindow only creates SysProcAttr when it is nil.
//
// A caller with nothing to cancel (the restart sentinel) passes
// context.Background(): the command still gets the verbatim command line, and
// with no Cancel/WaitDelay there is no watcher goroutine either.
func CmdExeContext(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd", "/C", command)
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Verbatim: no quoting, no escaping. `cmd.exe /C <command>` is exactly what
	// an interactive prompt would run.
	cmd.SysProcAttr.CmdLine = "cmd.exe /C " + command
	return cmd
}
