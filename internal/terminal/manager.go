package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"clawbench/internal/model"
)

// refuseOverWebSocket upgrades the request only to send one error frame, then
// closes it. Used by every "cannot open a session" path so the client sees why
// instead of a bare HTTP error. A failed upgrade is silently ignored (there is
// nobody left to tell).
func refuseOverWebSocket(w http.ResponseWriter, r *http.Request, errCode, msg string, closeStatus websocket.StatusCode) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: originPatterns(r)})
	if err != nil {
		return
	}
	sendWSError(conn, errCode, msg)
	_ = conn.Close(closeStatus, errCode)
}

// originPatterns is the WebSocket origin allow-list: same-origin by default,
// plus the localhost dev frontends that proxy to the backend. Shared by every
// Accept call in this file so the four of them cannot drift apart.
func originPatterns(r *http.Request) []string {
	return []string{
		"http://" + r.Host,
		"https://" + r.Host,
		"http://localhost:*",
		"https://localhost:*",
		"http://127.0.0.1:*",
		"https://127.0.0.1:*",
	}
}

// Manager manages terminal sessions for the application.
// It is a standalone service (not integrated with session_runtime.go) because
// terminal sessions have a fundamentally different lifecycle from AI sessions.
type Manager struct {
	mu          sync.Mutex
	sessions    map[string]*Session // keyed by session ID
	cfg         TerminalConfig
	port        int
	maxSessions int
	// recordCommand persists a command the user submitted at a shell prompt.
	// Injected by the handler layer (SetTerminalManager) because persisting it
	// belongs to the service package, which already imports this one — calling
	// it directly here would create an import cycle.
	recordCommand func(projectPath, command string)
}

// TerminalConfig holds the terminal configuration.
// We define a local copy to avoid circular imports with the model package.
type TerminalConfig struct {
	Enabled      bool
	IdleTimeout  string
	BufferLines  int
	MaxLineBytes int
	MaxBufferMB  int
	MaxSessions  int
}

// NewManager creates a new terminal manager.
func NewManager(cfg model.TerminalConfig, port int) *Manager {
	tc := TerminalConfig{
		Enabled:      cfg.Enabled,
		IdleTimeout:  cfg.IdleTimeout,
		BufferLines:  cfg.BufferLines,
		MaxLineBytes: cfg.MaxLineBytes,
		MaxBufferMB:  cfg.MaxBufferMB,
		MaxSessions:  cfg.MaxSessions,
	}
	return &Manager{
		sessions:    make(map[string]*Session),
		cfg:         tc,
		port:        port,
		maxSessions: cfg.MaxSessions,
	}
}

// SetCommandRecorder installs the sink for commands submitted at a shell
// prompt. Passing nil disables capture.
func (m *Manager) SetCommandRecorder(fn func(projectPath, command string)) {
	m.mu.Lock()
	m.recordCommand = fn
	m.mu.Unlock()
}

// HasCommandRecorder reports whether a command sink is installed.
//
// Exported because the injection point is the handler package (see
// handler.SetTerminalManager): a second manager creation site there that forgot
// to install the sink would make /api/terminal/history silently stay empty, and
// only a check from that side can observe it.
func (m *Manager) HasCommandRecorder() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recordCommand != nil
}

// Close shuts down the manager and all active sessions.
func (m *Manager) Close() {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*Session)
	m.mu.Unlock()

	closeSessions(sessions)
	slog.Info("terminal: manager closed", slog.Int("sessions", len(sessions)))
}

// closeSessions closes every session concurrently.
//
// Session.Close waits up to 3s for SIGTERM before escalating to SIGKILL, and
// interactive shells routinely ignore SIGTERM — so a serial loop costs N×3s.
// That is not a cosmetic delay: the data-directory lock is held until the
// process exits, so with 10 terminals open the outgoing server blocked the
// replacement for 30s, longer than the new process waits for the lock, and the
// restart left the service down. Sessions share no state (each has its own
// mutex, PTY and process group), so closing them in parallel collapses the
// drain to the slowest single session (~3s).
func closeSessions(sessions map[string]*Session) {
	var wg sync.WaitGroup
	wg.Add(len(sessions))
	for _, s := range sessions {
		go func(s *Session) {
			defer wg.Done()
			s.Close()
		}(s)
	}
	wg.Wait()
}

// StartSSHSession opens an SSH shell and registers it as a session. The dial
// happens here so a failure is reported to the caller (the connect dialog)
// before any tab exists. The caller then attaches with the ordinary
// `/api/terminal/ws?session=<id>` path.
//
// The error code is one of the ErrCodeSSH* constants; the raw error is kept for
// logging.
func (m *Manager) StartSSHSession(projectPath string, target SSHTarget, cols, rows uint16) (sessionID string, errCode string, err error) {
	m.mu.Lock()
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return "", ErrCodeSSHSessionFailed, fmt.Errorf("terminal disabled")
	}
	if !m.hasSessionSlotLocked() {
		m.mu.Unlock()
		return "", ErrCodeSessionLimit, fmt.Errorf("max sessions (%d) reached", m.maxSessions)
	}
	cfg := m.cfg
	m.mu.Unlock()

	session, dialErr := NewSSHSession(projectPath, target, cfg, cols, rows)
	if dialErr != nil {
		return "", classifySSHError(dialErr), dialErr
	}

	// Register under the same rules as a local session: the slot limit was
	// checked above, and re-check under the lock in case another request took
	// the last slot while this one was dialing.
	m.mu.Lock()
	if m.maxSessions > 0 && len(m.sessions) >= m.maxSessions {
		m.evictDisconnectedSessions()
		if len(m.sessions) >= m.maxSessions {
			m.mu.Unlock()
			session.Close()
			return "", ErrCodeSessionLimit, fmt.Errorf("max sessions (%d) reached", m.maxSessions)
		}
	}
	sid := session.ID()
	session.onClose = func() {
		m.mu.Lock()
		delete(m.sessions, sid)
		m.mu.Unlock()
	}
	m.sessions[sid] = session
	m.mu.Unlock()

	slog.Info(
		"terminal: new SSH session created",
		slog.String("session", sid),
		slog.String("project", projectPath),
		slog.String("host", target.Host),
		slog.Int("port", target.Port),
		slog.String("user", target.User),
	)
	return sid, "", nil
}

// StartSerialSession opens a serial port on a device and registers it as a
// terminal session (design §5 A: a serial port is shown in an ordinary terminal
// tab). The open happens here so a failure (device offline, no serial
// capability, port busy) is reported to the caller before any tab exists.
//
// errCode is one of the ErrCodeSerial* constants.
func (m *Manager) StartSerialSession(projectPath string, target SerialTarget) (sessionID string, errCode string, err error) {
	m.mu.Lock()
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return "", ErrCodeSSHSessionFailed, fmt.Errorf("terminal disabled")
	}
	if !m.hasSessionSlotLocked() {
		m.mu.Unlock()
		return "", ErrCodeSessionLimit, fmt.Errorf("max sessions (%d) reached", m.maxSessions)
	}
	cfg := m.cfg
	m.mu.Unlock()

	session, dialErr := NewSerialSession(projectPath, target, cfg)
	if dialErr != nil {
		return "", classifySerialError(dialErr), dialErr
	}

	m.mu.Lock()
	if m.maxSessions > 0 && len(m.sessions) >= m.maxSessions {
		m.evictDisconnectedSessions()
		if len(m.sessions) >= m.maxSessions {
			m.mu.Unlock()
			session.Close()
			return "", ErrCodeSessionLimit, fmt.Errorf("max sessions (%d) reached", m.maxSessions)
		}
	}
	sid := session.ID()
	session.onClose = func() {
		m.mu.Lock()
		delete(m.sessions, sid)
		m.mu.Unlock()
	}
	m.sessions[sid] = session
	m.mu.Unlock()

	slog.Info(
		"terminal: new serial session created",
		slog.String("session", sid),
		slog.String("project", projectPath),
		slog.String("device", target.DeviceID),
		slog.String("service", target.ServiceID),
	)
	return sid, "", nil
}

// HandleWebSocket handles a WebSocket connection request.
// If sessionID is provided and the session still exists, the client reconnects
// to that session. Otherwise, a new session is created — unless kind says the
// caller is reattaching to an SSH session that is gone, in which case it must
// NOT silently fall back to a local shell.
func (m *Manager) HandleWebSocket(w http.ResponseWriter, r *http.Request, projectPath, cwd, sessionID string, initialCols, initialRows uint16) error {
	return m.HandleWebSocketKind(w, r, projectPath, cwd, sessionID, initialCols, initialRows, "")
}

// HandleWebSocketKind is HandleWebSocket with an explicit session kind. A
// `kind=ssh` request whose session no longer exists is answered with an
// ssh_session_ended error frame and closed: a tab that was showing a remote
// shell must never quietly turn into a shell on the server instead.
func (m *Manager) HandleWebSocketKind(w http.ResponseWriter, r *http.Request, projectPath, cwd, sessionID string, initialCols, initialRows uint16, kind string) error {
	m.mu.Lock()

	// Check if terminal is disabled
	if !m.cfg.Enabled {
		m.mu.Unlock()
		return fmt.Errorf("terminal disabled")
	}

	var session *Session

	// Try to reconnect to existing session
	if sessionID != "" {
		if s, ok := m.sessions[sessionID]; ok && s.IsRunning() {
			session = s
			slog.Info(
				"terminal: reconnecting to existing session",
				slog.String("session", sessionID),
			)
		} else {
			// Session expired or closed — will create a new one below
			slog.Info(
				"terminal: session not found, creating new",
				slog.String("requested_session", sessionID),
			)
		}
	}

	if session == nil && kind == KindSSH {
		// An SSH session that is gone is GONE: reconnecting opens nothing, and
		// falling through would start a local shell on the server.
		m.mu.Unlock()
		refuseOverWebSocket(w, r, ErrCodeSSHSessionEnded, "ssh session ended", websocket.StatusNormalClosure)
		return nil
	}

	// Create new session if needed
	if session == nil {
		// Enforce session limit. Before rejecting, reclaim slots held by
		// sessions that lost their client (abrupt disconnect) without a graceful
		// "close" message. Because idle_timeout defaults to "0" (never), those
		// orphaned sessions would otherwise leak and block new terminals.
		// NOTE: m.mu is held here, so eviction works on the map directly.
		if !m.hasSessionSlotLocked() {
			m.mu.Unlock()
			// Upgrade to WebSocket just to send the error, then close
			refuseOverWebSocket(w, r, ErrCodeSessionLimit,
				fmt.Sprintf("max sessions (%d) reached", m.maxSessions), websocket.StatusPolicyViolation)
			return nil
		}

		newSession, err := NewSession(projectPath, cwd, m.cfg, initialCols, initialRows)
		if err != nil {
			m.mu.Unlock()
			// Send platform_unsupported instead of shell_start_failed
			// when the OS does not support PTY (e.g. Windows).
			errCode := ErrCodeShellFailed
			if errors.As(err, new(*PlatformError)) {
				errCode = ErrCodePlatformUnsupported
			}
			refuseOverWebSocket(w, r, errCode, err.Error(), websocket.StatusInternalError)
			return nil
		}

		// Set onClose callback so the session removes itself from the map
		// when the PTY process exits
		sid := newSession.ID()
		newSession.onClose = func() {
			m.mu.Lock()
			delete(m.sessions, sid)
			m.mu.Unlock()
		}

		m.sessions[sid] = newSession
		session = newSession
		slog.Info(
			"terminal: new session created",
			slog.String("session", sid),
			slog.String("project", projectPath),
			slog.String("cwd", cwd),
		)
	}

	m.mu.Unlock()

	// Upgrade to WebSocket. Keep this same-origin by default while allowing
	// localhost development frontends that proxy to the backend.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: originPatterns(r),
	})
	if err != nil {
		return fmt.Errorf("websocket upgrade failed: %w", err)
	}

	// Connect to the session (will kick any zombie client from reconnect race)
	if err := session.Connect(conn); err != nil {
		sendWSError(conn, ErrCodeShellFailed, err.Error())
		_ = conn.Close(websocket.StatusInternalError, "connect failed")
		return nil
	}

	// Handle WebSocket messages in a goroutine
	go m.handleClientMessages(session, conn)

	return nil
}

// handleClientMessages reads messages from the WebSocket and dispatches them.
// The conn parameter is passed to Disconnect so it only closes the connection
// it owns — not a newer connection that replaced it (reconnect race).
func (m *Manager) handleClientMessages(session *Session, conn *websocket.Conn) {
	defer session.Disconnect(conn)

	ctx := context.Background()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			// Client disconnected or error
			return
		}

		var msg ClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			slog.Debug("terminal: invalid client message", slog.String("error", err.Error()))
			continue
		}

		switch msg.Type {
		case "input":
			if err := session.HandleInput(msg.Data); err != nil {
				slog.Debug("terminal: input error", slog.String("error", err.Error()))
			}
		case "command":
			// Sent by the client immediately BEFORE the newline that submits the
			// line, so the foreground process is still the shell here and program
			// input (vim's `:wq`) can be rejected. Persisting is best-effort: a
			// failure must never disturb the terminal session.
			m.recordSubmittedCommand(session, msg.Data)
		case "resize":
			if err := session.HandleResize(msg.Cols, msg.Rows); err != nil {
				slog.Debug("terminal: resize error", slog.String("error", err.Error()))
			}
		case "replay_done":
			session.HandleReplayDone()
		case "close":
			sid := session.ID()
			session.Close()
			m.mu.Lock()
			delete(m.sessions, sid)
			m.mu.Unlock()
			return
		}
	}
}

// recordSubmittedCommand hands one submitted line to the recorder, after
// checking that the line really came from a shell prompt.
func (m *Manager) recordSubmittedCommand(session *Session, line string) {
	if line == "" {
		return
	}
	if !session.IsForegroundShell() {
		return
	}
	m.mu.Lock()
	rec := m.recordCommand
	m.mu.Unlock()
	if rec == nil {
		return
	}
	rec(session.ProjectPath(), line)
}

// hasSessionSlotLocked reports whether a new session can be created. If the
// limit is already reached it first evicts sessions that lost their client
// (abrupt disconnect) to reclaim leaked slots, then re-checks. The caller must
// hold m.mu.
func (m *Manager) hasSessionSlotLocked() bool {
	if m.maxSessions <= 0 || len(m.sessions) < m.maxSessions {
		return true
	}
	m.evictDisconnectedSessions()
	return m.maxSessions <= 0 || len(m.sessions) < m.maxSessions
}

// evictDisconnectedSessions closes any sessions that no longer have a live
// WebSocket client, so their slots can be reused for new terminals. It is
// called when the session limit is reached to recover slots leaked by abrupt
// client disconnects (which never send a graceful "close" message).
//
// The caller must hold m.mu. Sessions are removed from the map here and the
// orphaned PTYs are closed immediately; Session.Close only takes the session's
// own lock, so this does not deadlock while m.mu is held.
func (m *Manager) evictDisconnectedSessions() {
	orphaned := make([]*Session, 0)
	for id, s := range m.sessions {
		if !s.HasClient() {
			delete(m.sessions, id)
			orphaned = append(orphaned, s)
		}
	}
	for _, s := range orphaned {
		slog.Info(
			"terminal: evicting disconnected session to free slot",
			slog.String("session", s.ID()),
		)
		s.Close()
	}
}

// CloseSessionByID closes a specific terminal session by ID.
func (m *Manager) CloseSessionByID(id string) {
	m.mu.Lock()
	session, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	if ok {
		session.Close()
	}
}

// CloseAllSessions closes all terminal sessions.
func (m *Manager) CloseAllSessions() {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*Session)
	m.mu.Unlock()

	closeSessions(sessions)
}

// SessionStatus returns info about a specific session.
func (m *Manager) SessionStatus(id string) (found bool, cwd string, running bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.sessions[id]
	if !ok {
		return false, "", false
	}
	if !s.IsRunning() {
		delete(m.sessions, id)
		return false, "", false
	}
	return true, s.Cwd(), true
}

// AllSessionStatus returns info about all active sessions.
func (m *Manager) AllSessionStatus() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	var result []SessionInfo
	for id, s := range m.sessions {
		if !s.IsRunning() {
			delete(m.sessions, id)
			continue
		}
		result = append(result, SessionInfo{
			ID:      id,
			Cwd:     s.Cwd(),
			Running: true,
		})
	}
	return result
}

// SessionInfo describes a terminal session for API responses.
type SessionInfo struct {
	ID      string `json:"id"`
	Cwd     string `json:"cwd"`
	Running bool   `json:"running"`
}

// Config returns the terminal configuration for the frontend.
// Thread-safe: acquires read lock since Reconfigure writes m.cfg.
func (m *Manager) Config() TerminalConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// IsEnabled returns whether the terminal feature is enabled.
// Thread-safe: acquires read lock since Reconfigure writes m.cfg.
func (m *Manager) IsEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Enabled
}

// PlatformSupported reports whether this OS can run PTY sessions at all.
//
// It is a property of the platform, NOT of a running Manager, and that
// distinction matters: when the feature is switched off no Manager is created,
// and the status endpoint still has to answer "this OS cannot run a terminal"
// versus "the terminal is just switched off". Reporting false for the former
// while no manager exists made the settings switch look "unsupported" the
// moment the user turned the feature off.
//
// Mirrors the check in startPTY() — creack/pty does not implement ConPTY, so
// Windows always returns false.
func PlatformSupported() bool {
	return runtimeGOOS != "windows"
}

// IsPlatformSupported returns whether the current OS supports PTY sessions.
func (m *Manager) IsPlatformSupported() bool {
	return PlatformSupported()
}

// Reconfigure updates the terminal configuration at runtime.
// Existing sessions keep their original config; only new sessions
// will use the updated settings.
func (m *Manager) Reconfigure(cfg model.TerminalConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = TerminalConfig{
		Enabled:      cfg.Enabled,
		IdleTimeout:  cfg.IdleTimeout,
		BufferLines:  cfg.BufferLines,
		MaxLineBytes: cfg.MaxLineBytes,
		MaxBufferMB:  cfg.MaxBufferMB,
		MaxSessions:  cfg.MaxSessions,
	}
	m.maxSessions = cfg.MaxSessions
}

// SessionCount returns the number of active terminal sessions.
func (m *Manager) SessionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	count := 0
	for id, s := range m.sessions {
		if !s.IsRunning() {
			delete(m.sessions, id)
			continue
		}
		count++
	}
	return count
}

// sendWSError sends an error message over a WebSocket connection.
func sendWSError(conn *websocket.Conn, code, message string) {
	msg := ServerMessage{
		Type:    "error",
		ErrCode: code,
		Message: message,
	}
	data, _ := json.Marshal(msg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = conn.Write(ctx, websocket.MessageText, data)
}
