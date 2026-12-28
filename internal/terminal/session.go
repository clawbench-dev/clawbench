package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"clawbench/internal/sshclient"
)

// re-export killProcessGroupSig as killProcessGroup for use in session.go
func killProcessGroup(cmd *exec.Cmd, sig syscall.Signal) {
	killProcessGroupSig(cmd, sig)
}

// Session kinds. A tab is either a shell on this machine or an SSH session to
// another one; the difference reaches the UI as the tab's icon and as the two
// toolbar actions that only a local PTY can serve.
const (
	KindLocal = "local"
	KindSSH   = "ssh"
	// KindSerial is a serial port on a device (design §5 A: the byte stream is
	// shown in an ordinary terminal tab — raw bytes, no shell, no echo).
	KindSerial = "serial"
)

// Session represents a single terminal session (a local PTY shell or an SSH
// shell on another machine).
type Session struct {
	mu          sync.Mutex
	id          string
	projectPath string
	kind        string
	cwd         string
	be          backend
	buffer      *RingBuffer
	wsConn      *websocket.Conn
	wsMu        sync.Mutex // protects wsConn writes
	idleTimer   *time.Timer
	idleTimeout time.Duration
	cancelRead  context.CancelFunc
	done        chan struct{}
	running     bool
	exitCode    int
	closed      bool
	onClose     func() // called by waitSession after the session ends (set by Manager)

	// suppressOutput is set after Connect() sends the replay buffer to
	// prevent the duplicate prompt caused by SIGWINCH after fit() triggers
	// a resize. It is cleared by a short timer in HandleResize(), which
	// is the first message the client sends after receiving the replay.
	suppressOutput bool
}

// generateSessionID creates a random 8-byte hex string for session identification.
func generateSessionID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Fallback to timestamp-based ID (should never happen)
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// NewSession creates a new terminal session by starting a PTY in the given directory.
// initialCols and initialRows set the PTY's starting terminal size; if either is 0,
// startPTY falls back to 80x24.
func NewSession(projectPath, cwd string, cfg TerminalConfig, initialCols, initialRows uint16) (*Session, error) {
	ptmx, cmd, err := startPTY(cwd, initialCols, initialRows)
	if err != nil {
		return nil, err
	}
	return newSession(projectPath, cwd, KindLocal, &localBackend{ptmx: ptmx, cmd: cmd}, cfg), nil
}

// NewSSHSession opens a shell on another machine and wraps it in a Session.
// The dial happens here, so a failure (wrong password, unreachable host, bad
// key) comes back as an error the caller can report before any tab exists.
func NewSSHSession(projectPath string, target SSHTarget, cfg TerminalConfig, cols, rows uint16) (*Session, error) {
	sshCfg := sshConfig(target)
	sshCfg.Cols = int(cols)
	sshCfg.Rows = int(rows)
	var shell *sshclient.Shell
	var err error
	if target.ViaMappingLocalPort > 0 {
		// Through a port mapping: the bytes come from the mapping's loopback
		// listener, so the server never dials the (unreachable) target itself.
		shell, err = dialViaMapping(target, sshCfg)
	} else {
		shell, err = sshclient.Dial(sshCfg)
	}
	if err != nil {
		return nil, err
	}
	// An SSH session has no local working directory: the tab keeps whatever
	// title the caller gave it, and the two PTY-dependent toolbar actions
	// degrade (see Session.Cwd / IsForegroundShell).
	return newSession(projectPath, "", KindSSH, &sshBackend{shell: shell}, cfg), nil
}

// newSession builds the Session around an already-open backend and starts its
// read loop and exit monitor.
func newSession(projectPath, cwd, kind string, be backend, cfg TerminalConfig) *Session {
	idleTimeout, err := time.ParseDuration(cfg.IdleTimeout)
	if err != nil || idleTimeout == 0 {
		// 0 = never timeout; the session lives until it exits or the user
		// explicitly closes it. Empty string or invalid values mean the same.
		idleTimeout = 0
	}

	s := &Session{
		id:          generateSessionID(),
		projectPath: projectPath,
		kind:        kind,
		cwd:         cwd,
		be:          be,
		buffer:      NewRingBuffer(cfg.BufferLines, cfg.MaxLineBytes, cfg.MaxBufferMB*1024*1024),
		idleTimeout: idleTimeout,
		done:        make(chan struct{}),
		running:     true,
	}

	// Start idle timer only when timeout is configured (will be stopped when a client connects)
	if s.idleTimeout > 0 {
		s.idleTimer = time.AfterFunc(s.idleTimeout, func() {
			slog.Info(
				"terminal: session idle timeout",
				slog.String("project", s.projectPath),
				slog.String("session", s.id),
			)
			s.Close()
		})
	}

	// Start reading session output
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelRead = cancel
	go s.readOutput(ctx)

	// Monitor session exit
	go s.waitSession()

	return s
}

// ID returns the unique session identifier.
func (s *Session) ID() string {
	return s.id
}

// Kind reports whether this is a local shell or an SSH session.
func (s *Session) Kind() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kind
}

// readOutput reads output from the backend and broadcasts it to the WebSocket
// client while writing to the ring buffer.
func (s *Session) readOutput(ctx context.Context) {
	s.mu.Lock()
	be := s.be
	s.mu.Unlock()
	if be == nil {
		return
	}

	buf := make([]byte, 4096)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		n, err := be.Read(buf)
		if n > 0 {
			data := buf[:n]

			// Always write to ring buffer (for future replays)
			s.buffer.Write(data)

			// Send to WebSocket client unless suppressed (reconnect dedup)
			s.mu.Lock()
			suppressed := s.suppressOutput
			s.mu.Unlock()

			if !suppressed {
				msg := ServerMessage{
					Type: "output",
					Data: string(data),
				}
				s.sendToClient(msg)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Debug("terminal: read error", slog.String("error", err.Error()))
			}
			return
		}
	}
}

// waitSession waits for the session to end and notifies the client.
// This is the only place that reaps the session; Close() asks the backend to
// terminate and waits on s.done to avoid racing or double-waiting.
func (s *Session) waitSession() {
	s.mu.Lock()
	be := s.be
	s.mu.Unlock()
	exitCode := 0
	if be != nil {
		exitCode = be.Wait()
	}

	s.mu.Lock()
	alreadyClosed := s.closed
	s.running = false
	s.exitCode = exitCode
	s.closed = true
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	if s.cancelRead != nil {
		s.cancelRead()
	}
	onClose := s.onClose
	s.mu.Unlock()

	if !alreadyClosed {
		s.sendToClient(ServerMessage{
			Type: "exit",
			Code: exitCode,
		})
	}

	if be != nil {
		be.Close()
	}
	s.buffer.Reset()
	close(s.done)

	slog.Info(
		"terminal: session ended",
		slog.String("project", s.projectPath),
		slog.String("session", s.id),
		slog.String("kind", s.Kind()),
		slog.Int("exit_code", exitCode),
	)

	// Notify Manager to remove this session from the map
	if onClose != nil {
		onClose()
	}
}

// Connect attaches a WebSocket client to this session.
// If a previous client is still connected (e.g. zombie from disconnect race),
// it is kicked to allow the new client to take over.
func (s *Session) Connect(conn *websocket.Conn) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return fmt.Errorf("session is closed")
	}

	// Kick any existing client — this handles the race where the old
	// WebSocket's read loop hasn't exited yet (e.g. reconnect scenario).
	// Use StatusReplaced so the old client's frontend knows not to auto-reconnect.
	if s.wsConn != nil {
		slog.Info(
			"terminal: kicking existing client for new connection",
			slog.String("session", s.id),
		)
		s.wsMu.Lock()
		_ = s.wsConn.Close(StatusReplaced, "replaced by new client")
		s.wsMu.Unlock()
		s.wsConn = nil
	}

	// Stop idle timer — we have a client now
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}

	s.wsConn = conn

	// Send replay buffer and suppress output to prevent duplicate prompts.
	// When the client reconnects, it receives the replay buffer (which
	// includes the shell prompt), then calls fit() which sends a resize.
	// That resize triggers SIGWINCH, causing the shell to redraw its
	// prompt on top of the replay data. By suppressing output until
	// HandleResize() fires, the redraw is discarded.
	// Only suppress when there is actual replay data — on first connect
	// the buffer is empty and there's nothing to duplicate.
	replayData := s.buffer.Replay()
	if replayData != nil {
		s.suppressOutput = true
		s.sendToClientUnlocked(ServerMessage{
			Type: "replay",
			Data: string(replayData),
		})
	}

	// Send current status with session ID
	s.sendToClientUnlocked(ServerMessage{
		Type:      "status",
		SessionID: s.id,
		Cwd:       s.cwd,
		Running:   true,
	})

	return nil
}

// Disconnect removes the WebSocket client if it matches the given connection,
// and starts the idle timer.
// The conn parameter identifies which connection is disconnecting — if the
// session's active wsConn has been replaced by a newer client (reconnect race),
// we must NOT close the new connection.
func (s *Session) Disconnect(conn *websocket.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Only clear and close if the disconnecting connection is still the active one.
	// If a new client has already connected (replaced s.wsConn), this old
	// goroutine must not touch the new connection.
	if s.wsConn == conn {
		_ = s.wsConn.Close(websocket.StatusNormalClosure, "client disconnected")
		s.wsConn = nil
	}

	// Start idle timer if no clients are connected and timeout is configured
	if s.wsConn == nil && !s.closed && s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer.Reset(s.idleTimeout)
	}
}

// HandleInput processes an input message from the WebSocket client.
func (s *Session) HandleInput(data string) error {
	s.mu.Lock()
	be := s.be
	closed := s.closed
	s.mu.Unlock()

	// A closed session has no backend to write to. `be` is not cleared by
	// Close (the reaper still holds it), so without this check the answer
	// depends on whether the dead PTY happens to reject the write.
	if closed || be == nil {
		return fmt.Errorf("session not available")
	}

	_, err := be.Write([]byte(data))
	return err
}

// HandleResize processes a resize message from the WebSocket client.
func (s *Session) HandleResize(cols, rows uint16) error {
	s.mu.Lock()
	be := s.be
	closed := s.closed
	s.mu.Unlock()

	// Same as HandleInput: a closed session refuses outright instead of
	// relying on the dead PTY's Setsize to fail (it sometimes does not, which
	// made this answer depend on timing).
	if closed || be == nil {
		return fmt.Errorf("session not available")
	}

	return be.Resize(cols, rows)
}

// HandleReplayDone clears suppressOutput after the frontend confirms it has
// finished writing the replay buffer. This is the reliable signal that the
// SIGWINCH-induced redraw output from the preceding resize can now be
// forwarded to the client — the replay data is already on screen, so any
// new output should appear normally.
func (s *Session) HandleReplayDone() {
	s.mu.Lock()
	s.suppressOutput = false
	s.mu.Unlock()
}

// Close terminates the session, closes the WebSocket, and cleans up resources.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.running = false

	slog.Info(
		"terminal: closing session",
		slog.String("project", s.projectPath),
		slog.String("session", s.id),
	)

	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	if s.cancelRead != nil {
		s.cancelRead()
	}
	be := s.be
	s.mu.Unlock()

	if be != nil {
		be.Terminate()

		select {
		case <-s.done:
			// Session ended cleanly; waitSession reaped it.
		case <-time.After(3 * time.Second):
			be.ForceTerminate()
			select {
			case <-s.done:
			case <-time.After(1 * time.Second):
				slog.Warn(
					"terminal: session did not end after force terminate",
					slog.String("project", s.projectPath),
					slog.String("session", s.id),
				)
			}
		}
	}

	s.mu.Lock()
	if s.wsConn != nil {
		_ = s.wsConn.Close(websocket.StatusNormalClosure, "session closed")
		s.wsConn = nil
	}
	s.mu.Unlock()

	s.buffer.Reset()
}

// sendToClient sends a message to the WebSocket client (thread-safe).
func (s *Session) sendToClient(msg ServerMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendToClientUnlocked(msg)
}

// sendToClientUnlocked sends a message without acquiring the mutex (caller must hold lock).
func (s *Session) sendToClientUnlocked(msg ServerMessage) {
	if s.wsConn == nil {
		return
	}

	data, err := json.Marshal(msg)
	if err != nil {
		slog.Error("terminal: failed to marshal message", slog.String("error", err.Error()))
		return
	}

	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.wsConn.Write(ctx, websocket.MessageText, data); err != nil {
		slog.Debug("terminal: failed to send to client", slog.String("error", err.Error()))
	}
}

// ProjectPath returns the project path this session belongs to.
func (s *Session) ProjectPath() string {
	return s.projectPath
}

// CwdProbeSupported reports whether this platform can resolve the shell's live
// working directory (see Session.Cwd). When false, Cwd returns the launch
// directory only. Callers that must not act on a stale directory — e.g. a file
// drop that would upload into the wrong folder — should gate on this.
func CwdProbeSupported() bool {
	return cwdProbeSupported
}

// Cwd returns the shell's CURRENT working directory.
//
// The directory is probed live from the PTY's foreground process group, so it
// tracks `cd` (including inside nested shells) rather than reporting the
// directory the session was launched in. When the platform probe is
// unavailable or fails, it falls back to that launch directory.
//
// An SSH session has no local PTY, so there is nothing to probe and the answer
// is the empty string — the tab keeps the title its caller gave it.
//
// The probe is an ioctl plus a readlink, so it is done OUTSIDE the lock — and
// callers must never invoke this while already holding s.mu (e.g. from inside
// Connect), which would deadlock.
func (s *Session) Cwd() string {
	s.mu.Lock()
	be := s.be
	fallback := s.cwd
	s.mu.Unlock()

	if be != nil {
		if ptmx := be.ptyFile(); ptmx != nil {
			if dir, err := foregroundCwd(ptmx); err == nil && dir != "" {
				return dir
			}
		}
	}
	return fallback
}

// IsForegroundShell reports whether the process currently reading from the PTY
// is a shell. Used to decide whether a submitted line was typed at a prompt
// (worth remembering) or consumed by vim/less/ssh (not worth remembering).
//
// An SSH session answers false: there is no local process to inspect, so a
// line typed at the remote prompt is never recorded into this machine's
// command history.
//
// The probe is an ioctl plus a file read, so it is done OUTSIDE the lock, like
// Cwd.
func (s *Session) IsForegroundShell() bool {
	s.mu.Lock()
	be := s.be
	s.mu.Unlock()
	if be == nil {
		return false
	}
	return ForegroundIsShell(be.ptyFile())
}

// HasClient reports whether the session currently has an active WebSocket client.
func (s *Session) HasClient() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.wsConn != nil
}

// IsRunning reports whether the session is still alive.
func (s *Session) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running && !s.closed
}

// localPTY returns the PTY of a local session, or nil for an SSH one. Test-only
// seam: the production code goes through the backend.
func (s *Session) localPTY() *os.File {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.be == nil {
		return nil
	}
	return s.be.ptyFile()
}

// localCmd returns the shell process of a local session, or nil for an SSH one.
// Test-only seam, like localPTY.
func (s *Session) localCmd() *exec.Cmd {
	s.mu.Lock()
	defer s.mu.Unlock()
	if lb, ok := s.be.(*localBackend); ok {
		return lb.cmd
	}
	return nil
}
