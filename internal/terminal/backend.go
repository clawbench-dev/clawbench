package terminal

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
)

// backend is the process-or-session end of a terminal. Everything else in
// Session — the ring buffer, replay, the WebSocket protocol, the idle timer —
// works on bytes and does not care where they come from.
//
// Two implementations: localBackend (a shell on this machine, via a PTY) and
// sshBackend (a shell on another machine, via internal/sshclient). The serial
// design (docs/plans/2026-12-21-device-serial-stream-design.md §3) adds a third.
type backend interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Resize(cols, rows uint16) error
	// Terminate asks the session to end: the local PTY signals its process
	// group, an SSH session closes its channel.
	Terminate()
	// ForceTerminate escalates when Terminate did not end the session in time.
	// The local PTY sends SIGKILL; an SSH channel is already closed by
	// Terminate, so it is a no-op there.
	ForceTerminate()
	// Wait blocks until the session has ended and returns its exit code.
	Wait() int
	// Close releases the underlying handle.
	Close()
	// ptyFile exposes the PTY for the Linux /proc probes (live cwd, "is the
	// foreground process a shell"). Backends without a local PTY return nil,
	// which is what makes those probes degrade instead of lie.
	ptyFile() *os.File
}

// localBackend is a shell started on this machine behind a PTY.
type localBackend struct {
	ptmx *os.File
	cmd  *exec.Cmd
}

func (b *localBackend) Read(p []byte) (int, error)  { return b.ptmx.Read(p) }
func (b *localBackend) Write(p []byte) (int, error) { return b.ptmx.Write(p) }

func (b *localBackend) Resize(cols, rows uint16) error {
	return pty.Setsize(b.ptmx, &pty.Winsize{Cols: cols, Rows: rows})
}

func (b *localBackend) Terminate() {
	if b.cmd != nil && b.cmd.Process != nil {
		killProcessGroup(b.cmd, syscall.SIGTERM)
	}
}

func (b *localBackend) ForceTerminate() {
	if b.cmd != nil && b.cmd.Process != nil {
		killProcessGroup(b.cmd, syscall.SIGKILL)
	}
}

// Wait reaps the shell and reports its exit code. A shell that was killed by a
// signal (no exit status) reports 0, matching what the tab used to show.
func (b *localBackend) Wait() int {
	if b.cmd == nil {
		return 0
	}
	err := b.cmd.Wait()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 0
}

func (b *localBackend) Close() {
	if b.ptmx != nil {
		_ = b.ptmx.Close()
	}
}

func (b *localBackend) ptyFile() *os.File { return b.ptmx }
