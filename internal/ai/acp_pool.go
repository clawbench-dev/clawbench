package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// ---------------------------------------------------------------------------
// configKilledConnectionError — typed error for set_config_option killing the connection
// ---------------------------------------------------------------------------

// configKilledConnectionError indicates that a SetSessionConfigOption call
// caused the agent process to crash or exit, killing the ACP connection.
// This is a retryable error — the connection is already marked dead and will
// be respawned on the next prompt attempt.
type configKilledConnectionError struct {
	configID string // "model", "thinkingEffort", or "mode"
	value    string // the value that caused the crash
	diag     crashDiagnostics
}

func (e *configKilledConnectionError) Error() string {
	s := "acp: set_config_option(" + e.configID + ") killed connection"
	if e.value != "" {
		s += " (value=" + e.value + ")"
	}
	if diagStr := e.diag.String(); diagStr != "" {
		s += diagStr
	}
	return s
}

// ConfigID returns the config ID that caused the crash (e.g., "model").
func (e *configKilledConnectionError) ConfigID() string { return e.configID }

// Value returns the config value that caused the crash.
func (e *configKilledConnectionError) Value() string { return e.value }

// errConfigKilledConnection creates a configKilledConnectionError for the given config ID.
func errConfigKilledConnection(configID, value string) error {
	return &configKilledConnectionError{configID: configID, value: value}
}

// errConfigKilledConnectionWithDiag creates a configKilledConnectionError with crash diagnostics.
func errConfigKilledConnectionWithDiag(configID, value string, diag crashDiagnostics) error {
	return &configKilledConnectionError{configID: configID, value: value, diag: diag}
}

// isConfigKilledConnection reports whether the error indicates a set_config_option
// call killed the agent connection. These errors are retryable.
func isConfigKilledConnection(err error) bool {
	var e *configKilledConnectionError
	return errors.As(err, &e)
}

// ---------------------------------------------------------------------------
// agentNoRunError — typed error for a structurally successful but empty turn
// ---------------------------------------------------------------------------

// agentNoRunError indicates the agent accepted a prompt and returned a normal
// PromptResponse (stopReason=end_turn, no transport error) yet produced no
// model output and consumed no tokens — i.e. the model was never called.
//
// Why this needs its own type: the ACP protocol has no way to express "the
// turn was skipped". StopReason only carries end_turn/cancelled/refusal and
// PromptResponse has no content field, so a skipped turn is wire-identical to
// "the model answered with nothing". Without this check ClawBench renders the
// skipped turn as "AI returned no content", which sends the user down the wrong
// path — retrying the same prompt against the same unhealthy agent fails again,
// while reconnecting fixes it.
//
// Retryable: the connection is marked dead so the next attempt respawns the
// agent and recovers the session via ResumeSession.
type agentNoRunError struct {
	stopReason string
	wallMs     int
}

func (e *agentNoRunError) Error() string {
	return fmt.Sprintf("acp: agent ran no model request (stopReason=%s, wall_ms=%d)", e.stopReason, e.wallMs)
}

// StopReason returns the PromptResponse stop reason that accompanied the empty turn.
func (e *agentNoRunError) StopReason() string { return e.stopReason }

// isAgentNoRun reports whether the error indicates a skipped (no-model) turn.
func isAgentNoRun(err error) bool {
	var e *agentNoRunError
	return errors.As(err, &e)
}

// looksLikeAgentNoRun reports whether a completed turn produced no work at all.
//
// Detection is deliberately conservative — every condition must hold:
//   - the turn ended normally (stopReason=end_turn, not cancelled/refusal)
//   - zero model-output notifications (no text, thinking, or tool call)
//   - zero token usage, from both the PromptResponse and the turn accumulator
//
// Requiring zero usage as well as zero output keeps this from firing on a
// genuinely empty-but-real model response, which still bills input tokens.
// Only a turn that touched no model at all has both at zero.
func looksLikeAgentNoRun(stopReason string, outputEvents int64, inputTokens, outputTokens, totalTokens int) bool {
	if stopReason != string(acp.StopReasonEndTurn) {
		return false
	}
	if outputEvents != 0 {
		return false
	}
	return inputTokens == 0 && outputTokens == 0 && totalTokens == 0
}

// ---------------------------------------------------------------------------
// acpInitTimeoutError — typed error for an agent that never answered Initialize
// ---------------------------------------------------------------------------

// acpInitTimeoutError indicates the agent process was started but did not answer
// the ACP Initialize handshake within acpInitializeTimeout. The process exists
// yet never reached protocol readiness — typically because npx is still
// downloading packages, the machine is starved, or the agent is blocked on a
// network call.
//
// Why this needs its own type: the SDK reports the deadline as InternalError
// (-32603) whose data carries "context deadline exceeded", which
// isACPPeerDisconnected classifies as a retryable disconnect. For Initialize
// that classification is wrong twice over:
//   - retrying repeats the SAME handshake and burns a second full timeout, so
//     the user waits 2×60s for a failure that was already decided;
//   - the UI falls back to the generic "AI backend exited abnormally", which
//     points at the model/backend rather than at a startup problem.
//
// Not retryable: ExecuteStream surfaces it immediately with
// ReasonAgentInitTimeout so the user sees an actionable "agent failed to start"
// message and can retry deliberately.
//
// Deliberately does NOT implement Unwrap. Unwrapping would expose the SDK's
// *RequestError to errors.As, and acpErrorDetails would then stamp a
// meaningless "[-32603]" code onto a timeout that has no JSON-RPC meaning.
type acpInitTimeoutError struct {
	agentID string
	timeout time.Duration
	cause   error
}

func (e *acpInitTimeoutError) Error() string {
	return fmt.Sprintf("acp: agent %q did not initialize within %s: %v", e.agentID, e.timeout, e.cause)
}

// AgentID returns the agent that failed to initialize.
func (e *acpInitTimeoutError) AgentID() string { return e.agentID }

// Timeout returns the handshake budget that was exhausted.
func (e *acpInitTimeoutError) Timeout() time.Duration { return e.timeout }

// isACPInitTimeout reports whether the error is an agent Initialize timeout.
func isACPInitTimeout(err error) bool {
	var e *acpInitTimeoutError
	return errors.As(err, &e)
}

// ---------------------------------------------------------------------------
// ACPConnManager — singleton managing one ACP connection per ClawBench session
// ---------------------------------------------------------------------------

// ACPConnManager manages one ACP stdio connection per ClawBench session.
// Idle connections are reaped by a background sweep goroutine to prevent
// stale agent processes from consuming resources indefinitely.
type ACPConnManager struct {
	mu        sync.Mutex
	conns     map[string]*ACPConn // keyed by clawbenchSID
	stopSweep chan struct{}       // closed to stop the idle sweep goroutine

	// stopSweepOnce makes stopSweep closure idempotent: both GracefulStopAll
	// (shutdown path) and StopAll (deferred teardown) run on a graceful stop,
	// and a plain double close would panic on the second call.
	stopSweepOnce sync.Once

	// isSessionRunning is a callback that checks whether a session is
	// actively running. Set by the service layer to avoid circular imports.
	// If nil, idle sweep skips the running-check and closes all idle connections.
	isSessionRunning func(sessionID string) bool

	// spawnErrs remembers why the latest spawn initiated by
	// GetOrCreateConnNoSession failed, so the one caller that gets nil back
	// (the ACP session list endpoint) can say WHY instead of a bare
	// "unavailable". Keyed by the session-list connKey ("__list_sessions__:"
	// + agentID): a fresh conn for the same agent overwrites the record and a
	// successful spawn deletes it, so a stale reason can never be served after
	// a recovery. Guarded by spawnErrMu, not mu: the reason is recorded while
	// no conn map lock is held.
	spawnErrMu sync.Mutex
	spawnErrs  map[string]spawnErrorEntry
}

// spawnErrorEntry is one recorded spawn failure, stamped for TTL expiry.
type spawnErrorEntry struct {
	err error
	at  time.Time
}

const (
	// idleSweepInterval controls how often the background sweep runs.
	idleSweepInterval = 1 * time.Minute
	// idleConnTimeout is the maximum duration a connection can be idle
	// before it is closed and removed from the pool.
	idleConnTimeout = 5 * time.Minute
	// unsolicitedTurnIdleGrace replaces idleConnTimeout for a connection whose
	// backend can start a turn on its own after session/prompt returned
	// (BackendSpec.ACPUnsolicitedTurns, currently CodeBuddy's background_drain).
	//
	// Such an agent reports nothing while a background task runs: the session
	// looks idle and the only sign of life is the announcement that arrives
	// when the task finishes. Reaping the connection on the normal window kills
	// the process and with it the in-memory follow-up, so the result is lost
	// for good (the CLI does not replay it after a resume). The grace is a
	// compromise: long enough for real background work (builds, test suites),
	// still bounded so a forgotten session does not hold a process forever.
	unsolicitedTurnIdleGrace = 60 * time.Minute
	// minAliveConns is the minimum number of alive connections to keep
	// regardless of idle timeout. Even if more connections are idle,
	// the sweep will not kill them if only minAliveConns remain alive.
	minAliveConns = 3
	// defaultACPStallTimeout is the default no-progress watchdog window for a
	// running ACP prompt. The idle sweep skips actively-running sessions, and
	// conn.Prompt has no hard timeout, so without this a hung agent process
	// (alive but unresponsive) blocks the session forever.
	defaultACPStallTimeout = 30 * time.Minute
)

var (
	globalManager     *ACPConnManager
	globalManagerOnce sync.Once

	// acpInitializeTimeout bounds the ACP Initialize handshake (spawn → ready).
	// A healthy agent answers in ~1s, but the first launch of an npx-based
	// agent may spend far longer downloading packages, so the budget is
	// generous. Exceeding it is treated as a startup failure and is NOT
	// retried: see acpInitTimeoutError.
	//
	// A var (not a const) so tests can shrink it instead of waiting 60s; same
	// pattern as crashDiagWaitTimeout and loadWaitTimeout.
	acpInitializeTimeout = 60 * time.Second
)

// GetACPConnManager returns the singleton connection manager.
func GetACPConnManager() *ACPConnManager {
	globalManagerOnce.Do(func() {
		globalManager = &ACPConnManager{
			conns:     make(map[string]*ACPConn),
			stopSweep: make(chan struct{}),
		}
		go globalManager.idleSweep()
	})
	return globalManager
}

// StopAll closes all connections and stops the idle sweep goroutine.
// Called on server shutdown (deferred teardown; safe to call after
// GracefulStopAll — the sweep stop is idempotent).
func (m *ACPConnManager) StopAll() {
	// Stop the idle sweep goroutine
	m.stopSweepOnce.Do(func() {
		if m.stopSweep != nil {
			close(m.stopSweep)
		}
	})

	// Snapshot entries and clear the map under m.mu, then close each
	// connection OUTSIDE it: conn.close() kills the process group and waits
	// on it, so holding m.mu across it would block every pool reader behind
	// a process that is slow to die. Same rule GracefulStopAll's first phase
	// already follows.
	m.mu.Lock()
	conns := make([]*ACPConn, 0, len(m.conns))
	for sid, conn := range m.conns {
		conns = append(conns, conn)
		delete(m.conns, sid)
	}
	m.mu.Unlock()
	for _, conn := range conns {
		conn.close()
	}
}

// GracefulStopAll gives each running ACP prompt a chance to finish normally
// before the agent process is killed. It is called by the graceful-shutdown
// path AFTER WaitStreamsDrained, so most prompts have already completed and
// this is a backstop for prompts that outlived the wait deadline.
//
// Procedure:
//  1. Cancel every in-flight prompt's LOCAL context (promptCancel). This does
//     NOT send an ACP session/cancel notification to the agent — it unblocks
//     conn.Prompt locally with ctx.Err(), so ACPBackend's ExecuteStream emits
//     a "done" event and closes the event channel, letting the SessionExecutor
//     run Finalize (streaming=0). The agent process itself keeps running.
//  2. Wait up to grace for each agent process to exit on its own (a prompt
//     that completes right after the local cancel makes the agent exit).
//  3. SIGKILL whatever is still alive (the existing close() path) — most
//     agents will still be running here, since the local cancel does not tell
//     them to exit.
//
// The goal of this path is data durability (Finalize completed before the DB
// closes), NOT clean agent-process shutdown; agents are always reaped either
// here or by the deferred StopAll backstop.
//
// stopSweep is closed unconditionally (idempotently via stopSweepOnce) so the
// idle sweep cannot race the teardown by killing a connection while we are
// waiting on it.
func (m *ACPConnManager) GracefulStopAll(grace time.Duration) {
	m.stopSweepOnce.Do(func() {
		if m.stopSweep != nil {
			close(m.stopSweep)
		}
	})

	// Snapshot the connections under the lock, then cancel prompts outside it:
	// cancelPrompt takes c.mu which close() also takes — do not hold m.mu.
	m.mu.Lock()
	conns := make([]*ACPConn, 0, len(m.conns))
	for _, conn := range m.conns {
		conns = append(conns, conn)
	}
	m.mu.Unlock()

	for _, conn := range conns {
		conn.cancelPrompt()
	}

	deadline := time.Now().Add(grace)
	var stragglers []*ACPConn
	for _, conn := range conns {
		remain := time.Until(deadline)
		if remain <= 0 {
			stragglers = append(stragglers, conn)
			continue
		}
		if !conn.waitProcessExit(remain) {
			stragglers = append(stragglers, conn)
		}
	}

	// Close whatever is still alive (SIGKILL the process group). The map is
	// cleared under m.mu, then each connection is closed outside it: close()
	// kills the process group and waits on it.
	m.mu.Lock()
	remaining := make([]*ACPConn, 0, len(m.conns))
	for sid, conn := range m.conns {
		remaining = append(remaining, conn)
		delete(m.conns, sid)
	}
	m.mu.Unlock()
	for _, conn := range stragglers {
		conn.close()
	}
	for _, conn := range remaining {
		conn.close()
	}
}

// idleSweep periodically closes connections that have been idle for longer
// than idleConnTimeout. This prevents stale agent processes from consuming
// resources indefinitely after sessions complete without explicit deletion.
// Connections with actively running sessions are skipped.
func (m *ACPConnManager) idleSweep() {
	ticker := time.NewTicker(idleSweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopSweep:
			return
		case <-ticker.C:
			m.sweepOnce()
		}
	}
}

// idleEntry records an idle ACP connection candidate for the sweep to kill.
type idleEntry struct {
	sid          string
	lastActivity int64 // nano timestamp
}

// sweepOnce performs a single idle sweep pass.
// Connections that have been idle longer than idleConnTimeout are killed
// (but acpSID is preserved so the session can be recovered via ResumeSession).
// Connections with actively running sessions are skipped.
// At least minAliveConns alive connections are always preserved, even if idle.
// When more idle connections exist than can be killed, the least recently used
// ones are killed first (LRU eviction order).
func (m *ACPConnManager) sweepOnce() {
	toClose, aliveCount := m.collectIdleConns()

	// Sort oldest-first so that the least recently used connections are
	// killed first when the list must be truncated to maxKill.
	slices.SortFunc(toClose, func(a, b idleEntry) int {
		return cmp.Compare(a.lastActivity, b.lastActivity)
	})

	// Preserve at least minAliveConns alive connections.
	// maxKill may exceed len(toClose) when some alive connections are
	// recently-used or running (not in toClose); the cap only matters
	// when all idle candidates exceed the minimum.
	//
	// Note: aliveCount is based on the alive flag at scan time, but a
	// connection can become dead between the scan and the kill loop
	// (e.g., CloseConn). The kill loop re-checks conn.alive and skips
	// already-dead connections, so the actual number killed may be
	// fewer than maxKill. This is conservative: we end up preserving
	// more connections than the minimum, which is always safe.
	maxKill := aliveCount - minAliveConns
	if maxKill <= 0 {
		return // cannot kill any without dropping below minimum
	}
	if len(toClose) > maxKill {
		toClose = toClose[:maxKill]
	}

	m.killIdleConns(toClose)
}

// collectIdleConns scans the pool and returns idle connection candidates
// along with the total number of alive connections.
//
// The m.mu critical section ONLY snapshots the map: every conn.mu is taken
// after m.mu is released. Taking conn.mu while holding m.mu used to stall the
// whole pool behind one connection whose conn.mu was held for a long
// establish/setup (spawn + session/new + config reapply) — every GetConn /
// GetOrCreateConn / GetPendingApprovalSessionIDs call queued on m.mu, which is
// what made /api/ai/sessions/overview hang for minutes (issue #826).
// Connection fields read here (agent, clawbenchSID) are immutable, and the
// snapshot is safe even if a connection is removed concurrently: it is just
// checked and skipped.
func (m *ACPConnManager) collectIdleConns() (toClose []idleEntry, aliveCount int) {
	m.mu.Lock()
	type entry struct {
		sid  string
		conn *ACPConn
	}
	snapshot := make([]entry, 0, len(m.conns))
	for sid, conn := range m.conns {
		if conn == nil {
			continue
		}
		snapshot = append(snapshot, entry{sid: sid, conn: conn})
	}
	checker := m.isSessionRunning
	m.mu.Unlock()

	now := time.Now()
	for _, e := range snapshot {
		sid, conn := e.sid, e.conn
		// A busy connection (mid-establish or mid-turn) is skipped this sweep
		// rather than blocking the sweep loop behind its conn.mu.
		if !conn.mu.TryLock() {
			aliveCount++
			continue
		}
		lastActivity := conn.lastActivityNano()
		alive := conn.alive
		routed := conn.hasStreamRouteLocked() || conn.backgroundTasksRunning.Load()
		reapAfter := conn.idleReapTimeout()
		conn.mu.Unlock()

		if !alive {
			continue // already dead, will be respawned on next use
		}
		aliveCount++
		if routed || now.Sub(time.Unix(0, lastActivity)) < reapAfter {
			continue // not idle enough yet
		}
		// Skip connections with actively running sessions.
		if checker != nil && checker(sid) {
			continue
		}
		toClose = append(toClose, idleEntry{sid: sid, lastActivity: lastActivity})
	}
	return toClose, aliveCount
}

// killIdleConns re-checks and kills the given idle connection candidates.
// Each connection is re-checked under conn.mu to handle TOCTOU races:
// if the connection was used or started running between the scan and now,
// it is skipped.
func (m *ACPConnManager) killIdleConns(toClose []idleEntry) {
	for _, entry := range toClose {
		sid := entry.sid
		m.mu.Lock()
		conn, ok := m.conns[sid]
		m.mu.Unlock()

		if !ok {
			continue // already removed by CloseConn
		}

		if m.isSessionRunning != nil && m.isSessionRunning(sid) {
			continue
		}
		// Check the same connection we will actually reap, including a route
		// that may have opened since collectIdleConns. A busy connection (one
		// mid-establish holds conn.mu for seconds) is skipped this sweep: it
		// is by definition not idle, and waiting here would stall the sweep.
		if !conn.mu.TryLock() {
			continue
		}
		idleFor := time.Since(time.Unix(0, conn.lastActivityNano()))
		if conn.alive && idleFor >= conn.idleReapTimeout() && !conn.hasStreamRouteLocked() && !conn.backgroundTasksRunning.Load() {
			slog.Info("acp: idle sweep killing idle connection (preserving acpSID for recovery)",
				"clawbench_sid", sid, "idle_duration", idleFor)
			conn.killAndMarkDeadLocked()
		}
		conn.mu.Unlock()
	}
}

// SetSessionRunningChecker sets the callback used by idle sweep to check
// whether a session is actively running. Must be called once during startup
// by the service layer (avoids circular import between ai and service packages).
func (m *ACPConnManager) SetSessionRunningChecker(fn func(sessionID string) bool) {
	m.isSessionRunning = fn
}

// GetOrCreateConnNoSession returns an alive ACPConn for the given agent without
// creating an ACP session. It spawns the agent process and runs Initialize (which
// populates capabilities in the registry), but does NOT call NewSession or
// ResumeSession. Used by ServeACPSessions which needs an alive connection for
// ListSessions but no session.
// Returns nil if the connection could not be established; the reason is
// available from ConsumeLastSpawnError.
func (m *ACPConnManager) GetOrCreateConnNoSession(ctx context.Context, agent *model.Agent) *ACPConn {
	// Use a special key that won't collide with real session IDs.
	// This connection is shared across all ListSessions calls for this agent
	// until a real chat session claims it.
	connKey := "__list_sessions__:" + agent.ID

	m.mu.Lock()
	conn, ok := m.conns[connKey]
	if !ok {
		conn = newACPConn(agent, connKey)
		m.conns[connKey] = conn
	}
	m.mu.Unlock()

	if err := conn.EnsureAlive(ctx, ""); err != nil {
		slog.Warn("acp: GetOrCreateConnNoSession failed", "agent", agent.ID, "error", err)
		// Remember why: the caller gets nil back and would otherwise report a
		// bare "unavailable" for a failure whose reason (missing runtime,
		// wrong Node version, broken install) the child already put on stderr.
		// Keyed by the agent's session-list key so a retry overwrites the old
		// failure and the next successful spawn deletes it.
		m.recordSpawnError(connKey, err)
		// Clean up the failed connection entry
		m.mu.Lock()
		if c, exists := m.conns[connKey]; exists && c == conn {
			delete(m.conns, connKey)
		}
		m.mu.Unlock()
		return nil
	}
	// A successful spawn invalidates any earlier failure for this agent,
	// including records left by earlier conn instances that have since been
	// dropped from the pool.
	m.clearSpawnError(connKey)
	return conn
}

// spawnErrorTTL bounds how long a reported spawn failure stays readable. The
// caller reads it immediately after the failed call; the TTL only exists so a
// reason that nobody asked for does not pile up in the manager for the whole
// process lifetime.
const spawnErrorTTL = 2 * time.Minute

// recordSpawnError stores why spawning the agent failed under connKey
// ("__list_sessions__:" + agentID). A new failure overwrites the previous one.
func (m *ACPConnManager) recordSpawnError(connKey string, err error) {
	if err == nil || connKey == "" {
		return
	}
	m.spawnErrMu.Lock()
	defer m.spawnErrMu.Unlock()
	if m.spawnErrs == nil {
		m.spawnErrs = make(map[string]spawnErrorEntry)
	}
	now := time.Now()
	for k, v := range m.spawnErrs {
		if now.Sub(v.at) > spawnErrorTTL {
			delete(m.spawnErrs, k)
		}
	}
	m.spawnErrs[connKey] = spawnErrorEntry{err: err, at: now}
}

// clearSpawnError drops a recorded failure for connKey (called after a spawn
// succeeds).
func (m *ACPConnManager) clearSpawnError(connKey string) {
	m.spawnErrMu.Lock()
	defer m.spawnErrMu.Unlock()
	delete(m.spawnErrs, connKey)
}

// ConsumeLastSpawnError returns and forgets the reason the most recent
// GetOrCreateConnNoSession call for this agent failed. Returns nil when there is
// no recorded failure (or it has aged out). Consuming it keeps a stale reason
// from being attached to a later, unrelated request.
func (m *ACPConnManager) ConsumeLastSpawnError(agentID string) error {
	connKey := "__list_sessions__:" + agentID
	m.spawnErrMu.Lock()
	defer m.spawnErrMu.Unlock()
	entry, ok := m.spawnErrs[connKey]
	if !ok {
		return nil
	}
	delete(m.spawnErrs, connKey)
	if time.Since(entry.at) > spawnErrorTTL {
		return nil
	}
	return entry.err
}

// clearSpawnErrorForAgent drops any recorded spawn failure for the session-list
// conn of one agent. Kept for tests that need to isolate the shared manager.
func (m *ACPConnManager) clearSpawnErrorForAgent(agentID string) {
	m.clearSpawnError("__list_sessions__:" + agentID)
}

// GetOrCreateConn returns the ACPConn for a ClawBench session, creating one if needed.
// If the existing connection is dead, it respawns and tries to recover the session
// via ResumeSession. If recovery fails or there's no prior session, it creates a new one.
// Returns (conn, isNew, error) where isNew indicates whether a new ACP session was created.
func (m *ACPConnManager) GetOrCreateConn(ctx context.Context, agent *model.Agent, clawbenchSID, cwd string) (*ACPConn, bool, error) {
	m.mu.Lock()
	conn, ok := m.conns[clawbenchSID]
	m.mu.Unlock()
	if !ok {
		conn = newACPConn(agent, clawbenchSID)
		// Pre-populate acpSID from DB so ensureAliveWithSession can attempt
		// ResumeSession after a server restart. Done OUTSIDE m.mu: it is a DB
		// read and must not stall the pool (issue #826).
		if extID := getExternalSessionID(clawbenchSID); extID != "" {
			conn.acpSID = extID
			slog.Info("acp conn: pre-populated acpSID from DB for ResumeSession",
				"clawbench_sid", clawbenchSID, "acp_sid", extID)
		}
		conn.seedModeFromDB(agent)
		m.mu.Lock()
		if existing, exists := m.conns[clawbenchSID]; exists {
			conn = existing
		} else {
			m.conns[clawbenchSID] = conn
		}
		m.mu.Unlock()
	}

	isNew, err := conn.ensureAliveWithSession(ctx, cwd)
	if err != nil {
		return nil, false, err
	}
	return conn, isNew, nil
}

// GetOrCreateConnForLoad creates an ACPConn for a LoadSession operation.
// Unlike GetOrCreateConn, this sets loadTargetSID so that ensureAliveWithSession
// calls LoadSession instead of NewSession/ResumeSession.
// Returns (conn, error).
func (m *ACPConnManager) GetOrCreateConnForLoad(ctx context.Context, agent *model.Agent, clawbenchSID, acpSessionID, cwd string) (*ACPConn, error) {
	m.mu.Lock()
	conn, ok := m.conns[clawbenchSID]
	m.mu.Unlock()
	if !ok {
		conn = newACPConn(agent, clawbenchSID)
		// DB read — done outside m.mu so it cannot stall the pool (issue #826).
		conn.seedModeFromDB(agent)
		m.mu.Lock()
		if existing, exists := m.conns[clawbenchSID]; exists {
			conn = existing
		} else {
			m.conns[clawbenchSID] = conn
		}
		m.mu.Unlock()
	}

	conn.mu.Lock()
	conn.loadTargetSID = acpSessionID
	conn.mu.Unlock()

	_, err := conn.ensureAliveWithSession(ctx, cwd)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// NewSessionFallback forces a brand-new ACP session on the given ClawBench
// session's connection, ignoring any prior (unrecoverable) session mapping.
// Used when LoadSession/ResumeSession recovery fails after the agent process
// was killed (e.g. OOM/LMK) — the conversation continues in a fresh session
// rather than hard-failing the request.
//
// It clears acpSID and loadTargetSID so ensureAliveWithSession creates a new
// session instead of retrying the dead one. NOTE: ensureAliveWithSession falls
// back to the DB's external_session_id when the in-memory id is empty, so the
// caller must also have cleared that column (recoveryFailure does it for a
// session the agent reports as gone). Returns the conn on success, or nil if
// even a new session could not be established (the pool entry is cleaned up so
// a later request starts fresh).
func (m *ACPConnManager) NewSessionFallback(ctx context.Context, agent *model.Agent, clawbenchSID, cwd string) *ACPConn {
	m.mu.Lock()
	conn, ok := m.conns[clawbenchSID]
	if !ok {
		conn = newACPConn(agent, clawbenchSID)
		m.conns[clawbenchSID] = conn
	}
	m.mu.Unlock()

	// Drop the previous session mapping so ensureAliveWithSession goes down the
	// NewSession branch instead of retrying the unrecoverable session.
	conn.mu.Lock()
	conn.acpSID = ""
	conn.loadTargetSID = ""
	conn.mu.Unlock()

	if _, err := conn.ensureAliveWithSession(ctx, cwd); err != nil {
		slog.Warn("acp: NewSessionFallback failed, cleaning up connection",
			"clawbench_sid", clawbenchSID, "error", err)
		m.mu.Lock()
		if c, exists := m.conns[clawbenchSID]; exists && c == conn {
			delete(m.conns, clawbenchSID)
		}
		m.mu.Unlock()
		return nil
	}
	return conn
}

// GetConn returns the ACPConn for the given ClawBench session ID.
// Returns nil if no connection exists.
func (m *ACPConnManager) GetConn(clawbenchSID string) *ACPConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conns[clawbenchSID]
}

// GetConnByAgentID returns an alive ACPConn for the given agent ID.
// Returns nil if no alive connection exists for this agent.
//
// conn.agent is immutable after construction, so the candidate match needs no
// conn.mu — and it MUST NOT take conn.mu while holding m.mu: one connection
// mid-establish holds its conn.mu for seconds to minutes, which would stall
// every other manager caller on m.mu (issue #826). Only the liveness probe
// takes conn.mu, after m.mu has been released.
// A busy connection (conn.mu held by a long establish) is skipped rather than
// waited on: its liveness is already known from its atomic alive flag, and
// blocking here is what stalled the session list behind one slow spawn.
func (m *ACPConnManager) GetConnByAgentID(agentID string) *ACPConn {
	m.mu.Lock()
	var candidates []*ACPConn
	for _, conn := range m.conns {
		if conn != nil && conn.agent != nil && conn.agent.ID == agentID {
			candidates = append(candidates, conn)
		}
	}
	m.mu.Unlock()
	for _, conn := range candidates {
		if conn.aliveNow.Load() {
			return conn
		}
		if !conn.mu.TryLock() {
			continue
		}
		alive := conn.alive
		conn.mu.Unlock()
		if alive {
			return conn
		}
	}
	return nil
}

// CancelTurn sends an ACP Cancel notification for the given ClawBench session.
func (m *ACPConnManager) CancelTurn(clawbenchSID string) {
	m.mu.Lock()
	conn := m.conns[clawbenchSID]
	m.mu.Unlock()

	if conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		conn.CancelTurn(ctx)
		cancel()
	}
}

// CloseConn closes and removes the connection for the given ClawBench session ID.
func (m *ACPConnManager) CloseConn(clawbenchSID string) {
	m.mu.Lock()
	conn, ok := m.conns[clawbenchSID]
	if ok {
		delete(m.conns, clawbenchSID)
	}
	m.mu.Unlock()

	if ok {
		conn.close()
	}
}

// RemoveConn removes the connection for the given ClawBench session ID from the
// pool and returns it WITHOUT closing it. The caller owns the returned
// connection and must call conn.Close() (or close()) to reap the agent process —
// typically from a goroutine, since close() blocks on cmd.Wait(). Removing the
// map entry synchronously first closes the "rewind then immediately re-send"
// race where GetOrCreateConn would otherwise reuse the stale conn (whose acpSID
// still points at the old transcript) before the goroutine close ran.
func (m *ACPConnManager) RemoveConn(clawbenchSID string) *ACPConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	conn, ok := m.conns[clawbenchSID]
	if !ok {
		return nil
	}
	delete(m.conns, clawbenchSID)
	return conn
}

// DeleteSession best-effort tells the ACP agent to delete the session, then
// closes the connection. Used when a ClawBench session is permanently deleted.
// Failures are logged but not propagated — session deletion on the agent side
// is best-effort and the frontend must not depend on it.
func (m *ACPConnManager) DeleteSession(clawbenchSID string) {
	m.mu.Lock()
	conn, ok := m.conns[clawbenchSID]
	if ok {
		delete(m.conns, clawbenchSID)
	}
	m.mu.Unlock()

	if !ok {
		return
	}
	conn.deleteACPSession()
	conn.close()
}

// MarkIdle marks the connection for a ClawBench session as idle by setting
// lastUsed to the current time.
func (m *ACPConnManager) MarkIdle(clawbenchSID string) {
	m.mu.Lock()
	conn, ok := m.conns[clawbenchSID]
	m.mu.Unlock()

	if ok {
		conn.mu.Lock()
		conn.lastUsed = time.Now()
		conn.mu.Unlock()
	}
}

// ACPCachedState holds the cached ACP state for a connection.
type ACPCachedState struct {
	Mode          *ModeState
	Config        *ConfigOptionState
	Effort        *ThinkingEffortState
	ConfigOptions []ExtraConfigOption
	Commands      []AvailableCommandInfo
	ModelList     *ModelListState
	Plan          *PlanState
	Usage         *UsageState
	Team          *TeamState
	ReplayPending bool // true if LoadSession replay is still in progress (async goroutine)
}

// GetCachedStateByClawbenchSID returns the cached state for the connection
// owned by the given ClawBench session ID.
func (m *ACPConnManager) GetCachedStateByClawbenchSID(clawbenchSID string) ACPCachedState {
	m.mu.Lock()
	conn := m.conns[clawbenchSID]
	m.mu.Unlock()

	if conn == nil {
		return ACPCachedState{}
	}

	// Snapshot under stateMu (a leaf lock, so this cannot block on an in-flight
	// RPC the way c.mu can).
	conn.stateMu.Lock()
	currentModeID := conn.currentModeID
	currentThinkingEffortID := conn.currentThinkingEffortID
	currentModelID := conn.currentModelID
	planState := conn.cachedPlanState
	usageState := conn.cachedUsageState
	teamState := conn.cachedTeamState
	conn.stateMu.Unlock()
	replayPending := conn.loadSessionActive.Load()
	agentID := ""
	if conn.agent != nil {
		agentID = conn.agent.ID
	}

	if agentID == "" {
		return ACPCachedState{}
	}

	reg := GetAgentCapabilityRegistry()
	return ACPCachedState{
		Mode: reg.GetModeState(agentID, currentModeID),
		// Thinking levels are per MODEL (issue #637): resolve against the model
		// this session is actually running, not the agent's last-written list.
		Effort:        reg.GetThinkingEffortStateForModel(agentID, currentModelID, currentThinkingEffortID),
		ConfigOptions: conn.GetExtraConfigOptions(),
		ModelList:     reg.GetModelListState(agentID, currentModelID),
		Commands:      reg.GetCommands(agentID),
		Config:        conn.SessionConfigState(),
		Plan:          planState,
		Usage:         usageState,
		Team:          teamState,
		ReplayPending: replayPending,
	}
}

// GetCachedStateByAgentID returns agent-level capabilities from the registry
// for the given agent ID.
func (m *ACPConnManager) GetCachedStateByAgentID(agentID string) ACPCachedState {
	reg := GetAgentCapabilityRegistry()
	agentCap := reg.Get(agentID)
	if agentCap == nil || !agentCap.HasData() {
		return ACPCachedState{}
	}
	return ACPCachedState{
		Mode:      reg.GetModeState(agentID, ""),
		Effort:    reg.GetThinkingEffortState(agentID, ""),
		ModelList: reg.GetModelListState(agentID, ""),
		Commands:  reg.GetCommands(agentID),
		Config:    reg.GetConfigState(agentID),
	}
}

// GetCommandsByAgentID returns the cached slash commands for an agent from the registry.
func (m *ACPConnManager) GetCommandsByAgentID(agentID string) []AvailableCommandInfo {
	return GetAgentCapabilityRegistry().GetCommands(agentID)
}

// GetCurrentModelIDByAgentID returns the current model ID from any live ACP
// connection of the given agent. Returns "" if the agent has no active
// connection or none has selected a model yet. This lets /api/agents report
// the agent's currently-selected model as part of its cached ACP state, so the
// frontend can mark the correct default model on the merged model list.
func (m *ACPConnManager) GetCurrentModelIDByAgentID(agentID string) string {
	// Snapshot the matching conns under m.mu and read their state outside it:
	// conn.stateMu is a leaf lock, but taking it while holding the pool lock
	// still violates the "conn locks only after m.mu is released" rule and
	// stalls the pool for every other caller if a state holder is slow.
	m.mu.Lock()
	matched := make([]*ACPConn, 0, 2)
	for key, conn := range m.conns {
		if conn == nil {
			continue
		}
		if (conn.agent != nil && conn.agent.ID == agentID) || key == agentID {
			matched = append(matched, conn)
		}
	}
	m.mu.Unlock()

	for _, conn := range matched {
		conn.stateMu.Lock()
		modelID := conn.currentModelID
		conn.stateMu.Unlock()
		if modelID != "" {
			return modelID
		}
	}
	return ""
}

// SetConnForTest injects a connection for testing. Production code must not use this.
func (m *ACPConnManager) SetConnForTest(clawbenchSID string, conn *ACPConn) {
	m.mu.Lock()
	m.conns[clawbenchSID] = conn
	m.mu.Unlock()
}

// CloseConnsByAgentID closes all ACP connections for the given agent ID.
// Used when the agent's ACP command changes: its running processes were spawned
// with the previous one.
func (m *ACPConnManager) CloseConnsByAgentID(agentID string) {
	m.mu.Lock()
	var toClose []*ACPConn
	for sid, conn := range m.conns {
		// conn can be nil in tests that inject a placeholder; dereferencing it
		// would panic the whole process over a bookkeeping map.
		if conn != nil && conn.agent != nil && conn.agent.ID == agentID {
			delete(m.conns, sid)
			toClose = append(toClose, conn)
		}
	}
	m.mu.Unlock()
	for _, conn := range toClose {
		conn.close()
	}
}

// ---------------------------------------------------------------------------
// ACPConn — one ACP stdio connection for one ClawBench session
// ---------------------------------------------------------------------------

// ACPConn represents a dedicated ACP stdio connection for one ClawBench session.
// One session = one agent process = one ACP session. No sharing, no pooling.
//
// DEADLOCK SAFETY: Methods called from the SDK's processNotifications goroutine
// (via ClawBenchACPClient.SessionUpdate → mapACPSessionUpdate, mergeAndSyncCommands,
// handleConfigOptionSelect, RequestPermission, etc.) MUST NOT acquire c.mu.
// RPC methods like NewSession/ResumeSession hold c.mu while waiting for queued
// notifications to be processed (SDK waitNotificationsUpTo), so acquiring c.mu in
// a notification callback would deadlock.
//
// Safe patterns for notification callbacks:
//   - Read immutable fields (agent, clawbenchSID) directly without locking
//   - Use atomic operations (TouchSessionUpdate, SetToolInFlight)
//   - Use dedicated locks (metaMu, lastSetConfigMu) that don't interact with c.mu
//   - Use ClawBenchACPClient.mu (different lock) for client-internal state
//
// If an RPC must be made while holding c.mu (e.g. reapplyConfigOption), the only
// safe pattern is: unlock → RPC → re-lock. See reapplyConfigOption for an example.
type ACPConn struct {
	// Immutable fields — set once in newACPConn, never modified.
	// Safe to read without c.mu from any goroutine (including notification callbacks).
	agent        *model.Agent
	clawbenchSID string

	// capabilityOrigin says where this connection's reports come from: the
	// backend it was spawned for, and the capability-registry generation at that
	// moment. A connection outlives a backend switch (its process keeps running
	// until the switch closes it) and an agent delete; without this, a
	// notification arriving from it would be stored as if the current runtime had
	// reported it, resurrecting the lists the switch just cleared.
	capabilityOrigin CapabilityOrigin

	cwd string // project working directory, set on first ensureAliveWithSession
	mu  sync.Mutex

	cmd    *exec.Cmd
	conn   *acp.ClientSideConnection
	client *ClawBenchACPClient

	// stdoutFilter wraps the agent's stdout pipe to fix ACP protocol violations
	// (string-number IDs, non-JSON lines). Must be Close'd when the process dies
	// to unblock pending reads and prevent cleanup hangs.
	stdoutFilter *acpStdoutFilter

	// stderrCapture holds the newest bytes of the current agent process's
	// stderr (bounded ring, self-locking). It is the same object installed as
	// cmd.Stderr, which stderrTailOf reads. Cleared whenever the process it
	// belongs to is reaped.
	stderrCapture *stderrTailBuffer

	// rawRPC carries JSON-RPC calls for methods the typed surface does not
	// model (e.g. CodeBuddy's session/steer). Nil when not alive.
	rawRPC *acpRawRPC

	// acpSID is the ACP session ID. Populated from DB (ResumeSession) or
	// from NewSession response. Empty means no session yet.
	acpSID string

	// lastNewSessionResp stores the NewSessionResponse from the most recent
	// session/new so ExecuteStream can extract mode/config state. Cleared after reading.
	lastNewSessionResp *acp.NewSessionResponse

	// lastResumeSessionResp stores the ResumeSessionResponse from the most recent
	// session/resume so ExecuteStream can extract mode/config state. Cleared after reading.
	lastResumeSessionResp *acp.ResumeSessionResponse

	// lastLoadSessionResp stores the LoadSessionResponse from the most recent
	// session/load so the handler can extract mode/config state. Cleared after reading.
	lastLoadSessionResp *acp.LoadSessionResponse

	// wireConfigIDs maps internal category keys ("model"/"thought_level"/"mode")
	// to the config-option id the agent actually advertised in its session
	// config options. Populated by applyExtractedState (new/resume/load paths);
	// read by senders via resolveWireConfigID so config RPCs use the agent's
	// own ids instead of hardcoded guesses (e.g. claude-agent-acp advertises
	// "effort", not the historical "thinkingEffort").
	wireConfigIDs map[string]string

	// loadTargetSID is the ACP session ID to load via LoadSession.
	loadTargetSID string

	// loadSessionActive indicates that a LoadSession replay is in progress.
	loadSessionActive atomic.Bool

	// establishingSession is true from spawn until the new/resumed session's
	// config has been re-applied. While set, agent-reported mode/config
	// notifications for session-scoped categories are ignored entirely — they
	// are the agent's own persisted defaults, not the user's choice. See
	// SetEstablishingSession and configSelectDisposition.
	establishingSession atomic.Bool

	// liveness
	lastUsed time.Time
	alive    bool
	// aliveNow mirrors alive as an atomic so lock-free readers (GetConnByAgentID)
	// can check liveness without taking conn.mu, which a long establish may hold.
	aliveNow  atomic.Bool
	startedAt time.Time // when the agent process was spawned

	// lastSessionUpdate is the UnixNano timestamp of the most recent
	// SessionUpdate event received from the agent, updated atomically (no
	// lock) so the SessionUpdate callback can keep an async workflow's
	// connection alive without blocking the ACP notification processing
	// chain. A blocked notification chain would deadlock RPC calls like
	// NewSession, which wait for queued notifications to be processed
	// (see waitNotificationsUpTo in the ACP SDK).
	//
	// This tracks CONNECTION LIVENESS only (any notification counts) and
	// feeds the idle sweep via lastActivityNano. The stall watchdog must NOT
	// use it — see lastModelProgress.
	lastSessionUpdate atomic.Int64

	// lastModelProgress is the UnixNano timestamp of the most recent
	// MODEL-DRIVEN activity for the running prompt: agent text, thinking, or
	// a tool call/update. The stall watchdog compares against this, not
	// lastSessionUpdate, because agents also emit housekeeping notifications
	// that keep arriving while the model produces nothing at all — CodeBuddy
	// re-emits AvailableCommandsUpdate every ~8 minutes when its plugin
	// registry refreshes (and CurrentMode/ConfigOption/Usage updates are
	// similar). Keying the watchdog off lastSessionUpdate made it blind to a
	// hung turn: that 8-minute heartbeat always landed inside the 30-minute
	// window, so a prompt stuck on an upstream empty-stream never got killed.
	// Updated atomically for the same lock-free reason as lastSessionUpdate.
	lastModelProgress atomic.Int64

	// toolInFlight is true while the agent is executing a tool call (a
	// tool_use was emitted but no tool_result yet). A no-progress stall
	// watchdog treats an in-flight tool as activity, so long-running
	// legitimate tools (e.g. `sleep`, builds) are never killed.
	toolInFlight              atomic.Bool
	backgroundTasksRunning    atomic.Bool
	promptBackground          atomic.Pointer[promptBackgroundWork]
	backgroundSubagentStarted atomic.Bool

	// lastBackgroundActivity is when the session last produced a frame that
	// proves an agent-initiated (adopted) turn is still moving: model output,
	// a tool call/update, or a just-finished tool. Unlike lastModelProgress it
	// is what decides whether an adopted turn is still alive — see
	// backgroundTurnActivitySince for why age alone is the wrong measurement.
	lastBackgroundActivity atomic.Int64

	// pendingElicitations counts `elicitation/create` requests blocking on a
	// user answer. Like an in-flight tool, that is legitimate waiting, not a
	// stall — without this the watchdog would kill a connection whose only
	// "inactivity" is the user reading a question. Atomic so the watchdog can
	// read it without taking any lock.
	pendingElicitations atomic.Int64

	// turnOutputEvents counts the model-output notifications observed during
	// the current turn (agent text, thinking, tool calls). Reset at prompt
	// start. A turn that ends with stopReason=end_turn and zero output events
	// plus zero token usage never ran the model — see agentNoRunError.
	turnOutputEvents atomic.Int64

	// stallTimeout bounds how long a running prompt may go without any
	// SessionUpdate and without an in-flight tool before the connection is
	// terminated. Zero uses defaultACPStallTimeout; negative disables the
	// watchdog. See isStalled / startStallWatchdog.
	stallTimeout time.Duration

	// cmdWaitOnce ensures cmd.Wait() is called exactly once; the result is
	// cached in cmdWaitState for subsequent readers.
	cmdWaitOnce  sync.Once
	cmdWaitState *os.ProcessState

	// procMu serializes every process kill+reap operation (spawnLocked's old
	// process teardown, killAndMarkDeadLocked, close, killProcessLocked).
	// exec.Cmd.Wait() / Process.Wait() are NOT safe for concurrent invocation,
	// and the ACP idle sweep can race a new prompt for the same connection,
	// both trying to reap the same agent process. Only one goroutine may wait
	// on a given process at a time; otherwise the concurrent Wait can deadlock
	// and permanently hang the session (see the idle-sweep vs. new-prompt race).
	procMu sync.Mutex

	// stateMu guards the cached session state below. It is a LEAF lock: never
	// held across an RPC, and never held while acquiring c.mu.
	//
	// Why not c.mu: these fields are written by the SDK's notification
	// goroutine (mapACPSessionUpdate → SetCachedPlanState / SetCachedUsageState /
	// SetCachedModelListState / HasCurrentChanged / UpdateCachedCurrent). RPC
	// methods like NewSession/ResumeSession hold c.mu while waiting for queued
	// notifications to drain (SDK waitNotificationsUpTo), so taking c.mu from a
	// notification callback deadlocks: the RPC waits for notifications, the
	// notification waits for c.mu. The agent keeps emitting the whole time, the
	// SDK's bounded queue (1024) overflows, and the SDK kills the connection —
	// surfacing as "peer disconnected before response" while the process is
	// still alive (observed 2026-09-17, notification queue overflow).
	//
	// Lock order: c.mu → stateMu is allowed (RPC paths snapshot state);
	// stateMu → c.mu is forbidden.
	stateMu sync.Mutex

	// mcpVersion is the MCP policy hash this connection's session was created
	// with (see model.Config.MCPPolicyVersion). Compared on every turn: a
	// mismatch means the config or the agent's policy changed, so the next turn
	// reconnects with the new list. Guarded by c.mu (only touched from
	// ensureAliveWithSession, which holds it).
	mcpVersion string

	// providerVersion is the model-provider fingerprint this process was
	// spawned with (model.ProviderEnvVersion). Environment variables are fixed
	// at exec time, so editing a provider or re-binding an agent cannot reach a
	// live process — the next turn must respawn it. Guarded by c.mu.
	providerVersion string

	// cached state — populated from NewSession/ResumeSession responses.
	// Guarded by stateMu, NOT c.mu (see stateMu).
	currentModeID           string
	currentThinkingEffortID string
	currentModelID          string
	cachedPlanState         *PlanState
	cachedUsageState        *UsageState
	// cachedTeamState is the latest Agent Team snapshot (nil when the session
	// has no team). Written from the notification goroutine via
	// SetCachedTeamState, so it follows the same leaf-lock rule as the others.
	cachedTeamState *TeamState
	// memberToolCallIDs maps an Agent Team member name to the tool-call id of
	// the Agent spawn frame that created it. Team member content frames carry
	// only `_meta.memberEvent` (the member name), NOT parentToolCallId, so this
	// map is what lets the mapper backfill ParentToolCallID and reuse the
	// existing sub-agent grouping. Guarded by stateMu.
	memberToolCallIDs map[string]string

	// currentSelections is a generalized map for tracking the current
	// selection of any category (mode, thought_level, model, etc.).
	// The legacy fields (currentModeID, currentThinkingEffortID, currentModelID)
	// are kept for backward compatibility and are the canonical source of truth
	// for those well-known categories. This map is used for any additional
	// categories and as a unified access pattern. Guarded by stateMu.
	currentSelections map[string]string

	// extraConfigOptions are the agent-advertised select options ClawBench has
	// no dedicated plumbing for (see ExtraConfigOption). Kept on the connection
	// rather than the agent-level registry because the list itself is
	// session-scoped: codex-acp only advertises "Fast mode" for models that
	// support the faster tier, so an agent-wide cache would show the toggle in
	// sessions running a model that cannot honor it. Guarded by stateMu.
	extraConfigOptions []ExtraConfigOption
	// extraConfigOptionsKnown records that the agent has actually reported its
	// generic options. It distinguishes "never advertised any" (nothing to
	// emit) from "advertised, and the list is now empty" (the model no longer
	// supports the option — clients must be told to drop the toggle).
	extraConfigOptionsKnown bool

	// lastSetConfig tracks the last values successfully sent to the agent via
	// setSessionConfigOption. Used to avoid re-sending unchanged values.
	lastSetConfigMu sync.Mutex
	lastSetModel    string
	lastSetEffort   string
	lastSetMode     string

	// modelSwitchMu serializes the check-and-send-and-record sequence of a
	// model switch. shouldSetConfig + markConfigSet are not atomic on their own,
	// so without this a click-time apply (PATCH) racing the pre-prompt apply
	// could both pass the dedup check and send session/set_model twice — the
	// agent rejects the second with "Session is busy", and Prompt would then
	// abort the whole turn. A leaf lock: never held while taking c.mu.
	modelSwitchMu sync.Mutex

	// lastSetConfigs is the generalized version of lastSetModel/Effort/Mode.
	// For well-known categories, the legacy fields remain the canonical source.
	// For other categories, this map is used.
	lastSetConfigs map[string]string

	// autoApprove enables hands-off mode: all permission requests are
	// automatically approved with the first allow_* option.
	autoApprove bool

	// promptCancel is called when the agent process dies to unblock any
	// pending conn.Prompt call that would otherwise hang indefinitely.
	promptCancel context.CancelFunc

	// promptChain lets a mid-turn message join the running prompt as a follow-up
	// session/prompt (see acp_prompt_chain.go). Set and cleared with promptCancel.
	promptChain *promptChain

	// unsupportedConfigs tracks config IDs that the agent reported as unknown.
	unsupportedConfigs map[string]bool

	// listSessionsFn overrides ListSessions for testing. If nil, the real
	// ACP JSON-RPC call is used.
	listSessionsFn func(ctx context.Context, cursor *string) ([]acp.SessionInfo, *string, error)

	// setConfigOptionFn overrides the SetSessionConfigOption RPC for testing.
	// If nil, the real ACP JSON-RPC call is used (see setSessionConfigOption).
	// Invoked with the resolved wire config id so tests can assert which id a
	// given internal category maps to for the connection's agent.
	setConfigOptionFn func(ctx context.Context, acpSessionID, configID, value string) error

	// setConfigOptionRequestFn overrides the SetSessionConfigOption RPC for
	// testing with the FULL typed request. The string hook above cannot tell a
	// boolean option's wire form apart from the legacy string one — both carry
	// the text "false" — so a test that cares about the JSON type (an agent
	// rejecting `"false"` for a boolean option) must inspect the request.
	setConfigOptionRequestFn func(ctx context.Context, acpSessionID string, req acp.SetSessionConfigOptionRequest) error

	// rawCallFnForTest overrides the raw JSON-RPC side channel (CallRaw) for
	// testing. If non-nil, it is called instead of the real acpRawRPC. Needed
	// because newACPConn / SetAliveForTest never install a rawRPC, so CallRaw
	// would otherwise always fail with errRawConnClosed. Production code must
	// not set this.
	rawCallFnForTest func(ctx context.Context, method string, params any) (json.RawMessage, error)

	// resumeSessionFnForTest / loadSessionFnForTest override the two recovery
	// RPCs so recoverExistingSession's fallback can be unit-tested without a live
	// agent. Nil means use the real ACP call. Production code must not set these.
	resumeSessionFnForTest func(ctx context.Context, acpSID, cwd string) (*acp.ResumeSessionResponse, error)
	loadSessionFnForTest   func(ctx context.Context, acpSID, cwd string) (*acp.LoadSessionResponse, error)

	// metaMu guards accumulated per-agent _meta extensions for the current
	// turn. Unlike c.mu, it is safe to acquire from the ACP notification
	// goroutine (mapACPSessionUpdate) — it never interacts with RPC paths.
	metaMu sync.Mutex
	// metaAccum holds the merged _meta extensions observed during the turn
	// (CodeBuddy usage/trace/category). Consumed when emitting the final
	// metadata event in emitPromptResponseUsage and cleared each Prompt.
	metaAccum *MetaExtraction
	// metaCallSeen records which per-call usage notifications have already been
	// summed into metaAccum (guarded by metaMu). CodeBuddy reports one usage
	// update per model call and may re-deliver a notification; summing by
	// messageId keeps a retry from double-billing while still counting each
	// genuine call. Cleared with metaAccum.
	metaCallSeen map[string]struct{}

	// lastCompletedRequestID is the requestId of the most recently completed,
	// successful turn on this connection (guarded by metaMu). It backs a
	// defensive filter against a codebuddy CLI resume defect: when an ACP
	// session is reused across prompts, codebuddy occasionally re-emits the
	// final agent_message_chunk of the PREVIOUS turn at the start of the NEW
	// turn's stream, carrying the previous turn's requestId. Dropping chunks
	// whose requestId equals this value prevents that stale text from reaching
	// the UI / DB persistence and its stale _meta from polluting the message's
	// metadata. It must NOT be updated per-chunk (rolling): genuine chunks of
	// one turn share a single requestId, so a rolling update would drop the
	// whole stream. It is set only at the end of a successful turn.
	//
	// This is the turn's CANONICAL (first-seen) requestId — the value reported
	// in logs and persisted as the message's trace identity. It is NOT
	// sufficient on its own for the replay filter: see
	// lastCompletedRequestIDs below.
	lastCompletedRequestID string

	// lastCompletedRequestIDs is the full set of requestIds observed during the
	// last successfully completed turn, and is what the replay filter actually
	// consults (guarded by metaMu; same lifecycle as lastCompletedRequestID).
	//
	// WHY A SET, NOT A SINGLE ID (production incident, session fffc1395,
	// 2026-09-16): a CodeBuddy turn is NOT guaranteed to carry one requestId.
	// Every model generation / message group inside a turn gets its own
	// `codebuddy.ai/conversationRequestId`, so a long tool-using turn emits
	// several distinct requestIds — measured across 400 session transcripts:
	// 677 of 4891 turns (13.8%) carry two or more.
	//
	// Because the turn accumulator merges trace fields first-wins
	// (metaMergeTrace), the single scalar above ends up holding the turn's
	// FIRST requestId. The replayed chunk that CodeBuddy emits at the start of
	// the next turn carries the previous turn's LAST requestId — so the
	// equality check never matched, the stale chunk was forwarded, and its text
	// was concatenated in front of the new turn's reply. Observed in the DB as
	// the new message's first text block starting with the previous message's
	// entire conclusion (1231 chars in that incident), while CodeBuddy's own
	// transcript showed the two turns cleanly separated.
	//
	// Membership in the whole observed set closes that hole: any requestId the
	// previous turn ever used is recognized as belonging to it.
	lastCompletedRequestIDs map[string]struct{}

	// turnRequestIDs accumulates every requestId observed so far during the
	// CURRENT turn (guarded by metaMu). At the end of a successful turn it is
	// snapshotted into lastCompletedRequestIDs and reset, so the baseline
	// always describes exactly one turn and never becomes a rolling value.
	turnRequestIDs map[string]struct{}

	// adoptedTurnRequestID is the requestId of a turn the AGENT started on its
	// own (CodeBuddy background_drain — see acp_background_turn.go), or "" when
	// no such turn is in flight. Guarded by metaMu.
	//
	// It exists because CodeBuddy REUSES the session's conversationRequestId for
	// that turn. Measured on a production session (2026-11-08): the drain turn's
	// announcement carried the exact requestId the user's previous turn had just
	// finished with, so the replay filter above classified the whole NEW turn as
	// a replay of the previous one and dropped every agent_message_chunk. The
	// user saw a lone TaskOutput tool card with no text at all — tool calls are
	// not filtered, which is why only they survived.
	//
	// While this id is set, frames carrying it bypass the replay filter: they
	// provably belong to the turn currently being consumed, not to the one that
	// completed before it.
	adoptedTurnRequestID string

	// thinkingClose remembers which parents have already had their reasoning
	// announced as done this turn (see completeThinking in stream_seq.go).
	thinkingClose thinkingCloseState

	// compactReported is set once this connection has emitted its
	// compact_detected signal for the current compaction. CodeBuddy stamps the
	// compaction flag onto EVERY session update emitted while it compacts, so
	// without this latch the service layer would be told the same compaction
	// happened many times. Cleared at the start of every turn and when the
	// agent reports a cancelled/limit-reached compaction.
	compactReported atomic.Bool

	// compactDropPending holds a compaction that was DETECTED from a usage
	// collapse but whose compact_detected event could not be delivered (full
	// channel).
	//
	// A usage-drop detection is a one-shot state transition: the collapse is
	// compared against the previously cached snapshot, and the cache is then
	// overwritten with the collapsed value. If the event were dropped there
	// would be no second chance — the next comparison sees collapsed vs
	// collapsed. So the detection is remembered here and retried on the next
	// usage_update, where the same event can be delivered once the channel
	// drains.
	//
	// INVARIANT: this flag must never outlive the compaction it describes. It is
	// cleared by ClearCompactionState (turn start, cancelled compaction) and by
	// every successful report on ANY path (see noteCompactionReported). Leaving
	// it set would make the NEXT turn's first usage_update report a compaction
	// that turn never had.
	//
	// atomic, no lock needed — written from the ACP notification goroutine.
	compactDropPending atomic.Bool

	// wrapperToolCallIDs holds the toolCallIds of tool_call frames that were
	// dropped as envelope wrappers (openclaw's "tool_call: id: web_fetch, …").
	// The bridge keeps sending tool_call_update frames under that SAME id, and
	// those updates usually carry no title at all — so the id is the only thing
	// that can identify them as belonging to the dropped frame. Without this,
	// each update re-materializes the wrapper as a card whose name comes from
	// whatever the update's title resolves to (typically the kind fallback,
	// "Bash") and which never closes, because the real call reports under a
	// DIFFERENT id (see isACPToolCallWrapper).
	//
	// Bounded FIFO (wrapperToolCallIDCapacity) so a long session cannot grow it
	// without limit. Guarded by stateMu — same leaf-lock rule as the cached
	// session state below (this is written from the notification goroutine).
	wrapperToolCallIDs map[string]struct{}
	// wrapperToolCallOrder is the insertion order used to evict the oldest id
	// once wrapperToolCallIDs is full. Guarded by stateMu.
	wrapperToolCallOrder []string

	// pendingSteerIDs holds the clientUserMessageIds of mid-turn injections this
	// host issued that have not yet been observed on the wire. CodeBuddy echoes
	// the id back in the _meta of a `user_message_chunk` session update at the
	// exact point the injected message entered the turn (see
	// docs/dev/codebuddy_acp_extensions.md §9.6). Gating on OUR OWN id — rather
	// than emitting a boundary for every user_message_chunk — is what keeps
	// LoadSession replay and multi-page history broadcasts (which also use
	// user_message_chunk) from being mistaken for live injections.
	//
	// guarded by metaMu (same lock as lastCompletedRequestID; both are touched
	// from the notification goroutine and from the steer caller).
	pendingSteerIDs map[string]struct{}
}

// seedModeFromDB seeds the connection's current mode from the session's
// persisted context_state, so a respawn has something to re-apply.
//
// The value is kept even when the registry has no mode list yet (first ever
// connection for this agent): not knowing the options must not discard the
// user's choice, and an agent that rejects it answers -32602, which the config
// path already treats as "keep the agent's own". A value the registry DOES
// list the agent as not offering is dropped — re-sending it would fail on every
// resume.
func (c *ACPConn) seedModeFromDB(agent *model.Agent) {
	if c == nil || agent == nil {
		return
	}
	modeID := getSessionModeID(c.clawbenchSID)
	if modeID == "" {
		return
	}
	reg := GetAgentCapabilityRegistry()
	if reg.HasAvailableModes(agent.ID) && !reg.IsModeAvailable(agent.ID, modeID) {
		slog.Warn("acp conn: persisted mode is no longer offered by the agent, ignoring",
			"clawbench_sid", c.clawbenchSID, "mode_id", modeID, "agent", agent.ID)
		return
	}
	c.stateMu.Lock()
	c.currentModeID = modeID
	c.stateMu.Unlock()
	slog.Info("acp conn: pre-populated mode from DB for resume re-apply",
		"clawbench_sid", c.clawbenchSID, "mode_id", modeID)
}

// cancelPrompt cancels the in-flight prompt (if any) via the ACP protocol,
// giving the agent a chance to emit a terminal notification before we kill
// the process. Safe to call when no prompt is running.
func (c *ACPConn) cancelPrompt() {
	c.mu.Lock()
	promptCancel := c.promptCancel
	c.mu.Unlock()
	if promptCancel != nil {
		slog.Info("acp: graceful shutdown: cancelling in-flight prompt",
			"clawbench_sid", c.clawbenchSID, "acp_sid", c.acpSID)
		promptCancel()
	}
}

// waitProcessExit waits up to timeout for the agent process to exit on its own.
// Returns true if the process exited (or no process was running).
//
// The Wait goes through the connection's cmdWaitOnce (shared with
// reapProcess / waitProcessExitOnce) so it can never race a concurrent Wait on
// the same process — concurrent Process.Wait calls are unsafe and can deadlock
// (see reapProcess). If the deadline expires the goroutine stays blocked on
// Wait until the subsequent SIGKILL (via close) makes the process exit, then
// releases — it does not leak beyond the process lifetime.
func (c *ACPConn) waitProcessExit(timeout time.Duration) bool {
	c.mu.Lock()
	cmd := c.cmd
	c.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return true
	}
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		c.cmdWaitOnce.Do(func() {
			if state, err := cmd.Process.Wait(); err == nil {
				c.cmdWaitState = state
			}
		})
	}()
	select {
	case <-waitDone:
		return true
	case <-time.After(timeout):
		return false
	}
}

// TouchSessionUpdate records the current time as the connection's most recent
// SessionUpdate activity. It is lock-free (atomic store) so it can be called
// from the ACP notification processing goroutine without risking a deadlock:
// RPCs like NewSession hold c.mu while waiting for queued notifications to be
// processed, so if this callback took c.mu it would block notification
// processing and stall the RPC until timeout.
func (c *ACPConn) TouchSessionUpdate() {
	c.lastSessionUpdate.Store(time.Now().UnixNano())
}

// TouchModelProgress records the current time as the connection's most recent
// model-driven activity (agent text, thinking, or a tool call/update). The
// stall watchdog uses this instead of TouchSessionUpdate so housekeeping
// notifications (AvailableCommandsUpdate and friends) cannot mask a turn in
// which the model has stopped producing anything. Lock-free for the same
// reason as TouchSessionUpdate.
func (c *ACPConn) TouchModelProgress() {
	c.lastModelProgress.Store(time.Now().UnixNano())
}

// hasStreamRouteLocked includes retained prompts and agent-initiated turns,
// even before their service goroutine has claimed the session.
func (c *ACPConn) hasStreamRouteLocked() bool {
	if c.client == nil {
		return false
	}
	// Eviction can wait a sweep if a callback is changing routes.
	if !c.client.mu.TryLock() {
		return true
	}
	defer c.client.mu.Unlock()
	return len(c.client.sessionRoutes) > 0
}

// lastActivityNano returns the later of lastUsed and lastSessionUpdate as a
// UnixNano timestamp, representing the last time the connection did any work
// (either an explicit use or an incoming SessionUpdate from an async workflow).
// Must be called without holding c.mu.
func (c *ACPConn) lastActivityNano() int64 {
	lastUsedNano := c.lastUsed.UnixNano()
	if su := c.lastSessionUpdate.Load(); su > lastUsedNano {
		return su
	}
	return lastUsedNano
}

// idleReapTimeout is how long this connection must stay silent before the idle
// sweep may reap it. A backend that can start a turn on its own after the
// prompt returned gets the long grace: its background work is invisible to the
// host, and reaping the process would discard the follow-up (see
// BackendSpec.ACPUnsolicitedTurns). c.agent is set once at spawn and never
// mutated, so this is safe without c.mu.
func (c *ACPConn) idleReapTimeout() time.Duration {
	if c.backgroundSubagentStarted.Load() {
		return unsolicitedTurnIdleGrace
	}
	if c.agent != nil {
		if spec := model.FindSpecByBackend(c.agent.Backend); spec != nil && spec.ACPUnsolicitedTurns {
			return unsolicitedTurnIdleGrace
		}
	}
	return idleConnTimeout
}

// stallTimeout returns the effective no-progress watchdog window.
// 0 → defaultACPStallTimeout, negative → disabled (0).
func (c *ACPConn) effectiveStallTimeout() time.Duration {
	switch {
	case c.stallTimeout == 0:
		return defaultACPStallTimeout
	case c.stallTimeout < 0:
		return 0
	default:
		return c.stallTimeout
	}
}

// SetToolInFlight records whether the agent is currently executing a tool call.
// Set true when a tool_use is emitted and false when its tool_result arrives,
// so the stall watchdog treats long-running tools as active.
func (c *ACPConn) SetToolInFlight(inFlight bool) {
	c.toolInFlight.Store(inFlight)
	if !inFlight {
		// Tool boundaries carry a second meaning for an adopted turn: its
		// content frames are never ModelProgress, so without this its long
		// tool-only stretch would look silent. See
		// backgroundTurnActivitySince.
		c.TouchBackgroundTurnActivity()
	}
}

// TouchBackgroundTurnActivity records that the session produced a frame that
// proves a turn is still moving: model output, a tool call/update, or the fact
// that a tool just finished. Lock-free (atomic), so the SDK's notification
// goroutine can call it.
func (c *ACPConn) TouchBackgroundTurnActivity() {
	c.lastBackgroundActivity.Store(time.Now().UnixNano())
}

// backgroundTurnActivitySince reports how long the session has been silent in
// the sense that matters to an agent-initiated turn, given the turn started at
// turnStart.
//
// This is the ONLY thing that bounds an adopted turn's age. The service layer's
// backstop used to be a flat 30-minute cap on the whole turn, and it ended
// exactly the turns that mattered: one awaiting a CI pipeline sat inside a
// single tool call for 17 minutes and was killed at the cap while perfectly
// healthy (observed on a CodeBuddy background drain).
//
// So the clock measured is activity, not age — the same shape as the stall
// watchdog. Two mechanisms decide whether an adopted turn is alive, and they
// measure different things on purpose:
//
//   - the stall watchdog (isStalled): "no model output for the stall window AND
//     no tool in flight". It never fires while a tool runs, which is why it
//     cannot be the only guard — a background turn is almost always mid-tool.
//     It catches "announced, then died".
//   - this clock: "not a single frame of any kind for the quiet window". It
//     catches "mid-tool, then died", which is the shape that previously needed
//     the flat cap because it is invisible to the watchdog.
//
// It is deliberately independent of toolInFlight and pendingElicitations —
// those suppress the watchdog, and letting them suppress this one too would
// restore the unbounded turn the flat cap existed to prevent. A tool in flight,
// a background task or an unanswered approval card all keep an agent busy, but
// none of them stops it from emitting frames: a running background task reports
// spawn/state frames, and an approval is preceded by the tool call that needs
// it. Silence therefore still means something.
func (c *ACPConn) backgroundTurnActivitySince(turnStart time.Time, quiet time.Duration) time.Duration {
	last := c.lastBackgroundActivity.Load()
	start := turnStart.UnixNano()
	if last > start {
		start = last
	}
	return time.Since(time.Unix(0, start)) - quiet
}

// ResetTurnOutput zeroes the per-turn model-output counter. Called at prompt
// start so the count reflects only the current turn.
func (c *ACPConn) ResetTurnOutput() {
	c.turnOutputEvents.Store(0)
}

// RecordTurnOutput notes that the agent produced one model-output notification
// this turn (text, thinking, or a tool call). Lock-free so the ACP
// notification goroutine can call it without risking a deadlock.
func (c *ACPConn) RecordTurnOutput() {
	c.turnOutputEvents.Add(1)
}

// TurnOutputEvents returns how many model-output notifications the current
// turn produced. Zero after a completed turn means the model never ran.
func (c *ACPConn) TurnOutputEvents() int64 {
	return c.turnOutputEvents.Load()
}

// isStalled reports whether the running prompt has made no progress for the
// given window. Progress is defined as MODEL-DRIVEN activity (agent text,
// thinking, or a tool call/update) OR an in-flight tool call. A zero window
// disables the check.
//
// Deliberately NOT keyed off lastSessionUpdate: housekeeping notifications
// (AvailableCommandsUpdate, CurrentModeUpdate, UsageUpdate, ...) keep arriving
// while the model is producing nothing, so using the any-notification
// timestamp would let a hung turn run forever. See lastModelProgress.
//
// Legitimate long pauses stay protected by toolInFlight rather than by the
// heartbeat. The important one is a permission request awaiting user approval:
// the underlying tool's ToolCall is emitted before RequestPermission blocks
// and its ToolCallUpdate only arrives after the user answers, so the tool is
// in flight for the whole wait and this returns false no matter how long the
// user takes.
func (c *ACPConn) isStalled(timeout time.Duration) bool {
	if timeout <= 0 {
		return false
	}
	work := c.promptBackground.Load()
	if c.toolInFlight.Load() || (work != nil && work.suppressStall.Load()) {
		return false
	}
	// A question waiting on the user is legitimate waiting too (see
	// pendingElicitations). Same reasoning as an in-flight tool: no model
	// progress is expected until the user answers.
	if c.pendingElicitations.Load() > 0 {
		return false
	}
	last := c.lastModelProgress.Load()
	if last == 0 {
		last = c.lastUsed.UnixNano()
	}
	if last == 0 {
		// No activity recorded yet — treat as not stalled so a freshly
		// started prompt is never killed immediately.
		return false
	}
	return time.Since(time.Unix(0, last)) > timeout
}

// startStallWatchdog starts a goroutine that calls onStall once the running
// prompt has made no progress for the stall window. It stops when ctx is done
// or when the returned stop func is called. A disabled or zero timeout starts
// no goroutine and returns a no-op stop func.
func (c *ACPConn) startStallWatchdog(ctx context.Context, onStall func()) func() {
	timeout := c.effectiveStallTimeout()
	if timeout <= 0 {
		return func() {}
	}
	interval := timeout / 10
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	stop := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				if c.isStalled(timeout) {
					// The watchdog only JUDGES; what happens next is the
					// callback's decision (a user turn kills the process to
					// unblock its Prompt RPC, an adopted turn just ends its
					// stream). Naming a kill here was misleading: it read as
					// "the process is being terminated" even on paths that
					// deliberately leave the shared agent alive.
					slog.Warn("acp: no model progress for "+timeout.String()+", firing stall handler",
						"clawbench_sid", c.clawbenchSID)
					fired := false
					once.Do(func() { fired = true })
					if fired {
						onStall()
					}
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(stop) })
	}
}

// Cwd returns the project working directory for this connection,
// set on the first ensureAliveWithSession call. Used by CreateTerminal
// as a fallback when the ACP agent omits Cwd in terminal/create requests.
func (c *ACPConn) Cwd() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cwd
}

// newACPConn creates a new (uninitialized) ACPConn.
func newACPConn(agent *model.Agent, clawbenchSID string) *ACPConn {
	c := &ACPConn{
		agent:        agent,
		clawbenchSID: clawbenchSID,
		lastUsed:     time.Now(),
		alive:        false,
	}
	if agent != nil {
		// Snapshot the backend and the forget generation at spawn time: this
		// connection's reports describe THIS runtime, and they stop counting the
		// moment the agent is switched or deleted (see CapabilityOrigin).
		c.capabilityOrigin = CapabilityOrigin{
			Backend:    agent.Backend,
			Generation: GetAgentCapabilityRegistry().Generation(agent.ID),
		}
	}
	return c
}

// CapabilityOrigin reports where this connection's capability reports come from.
// Safe to call from any goroutine (the field is immutable after construction).
func (c *ACPConn) CapabilityOrigin() CapabilityOrigin {
	return c.capabilityOrigin
}

// ---------------------------------------------------------------------------
// Session-level state accessors
// ---------------------------------------------------------------------------

// AcpSID returns the ACP session ID for this connection.
func (c *ACPConn) AcpSID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acpSID
}

// AcpSessionID returns the ACP session ID, satisfying ai.RawRPCTransport.
func (c *ACPConn) AcpSessionID() string { return c.AcpSID() }

// CallRaw sends a JSON-RPC request for a method the typed SDK does not model
// (CodeBuddy's session/steer, Hermes's session/set_model). It rides the SDK's
// own connection, so it shares the wire lock and the id counter with typed
// calls.
//
// Safe to call while a prompt is in flight: it does not touch the prompt's
// context and never holds c.mu while waiting for the response (the same rule as
// reapplyConfigOption — holding c.mu across an RPC deadlocks the notification
// path).
//
// Returns errRawConnClosed when the connection is gone, and *RawRPCError when
// the agent answered with a JSON-RPC error.
func (c *ACPConn) CallRaw(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	rpc := c.rawRPC
	alive := c.alive && c.isAliveLocked()
	hook := c.rawCallFnForTest
	c.mu.Unlock()

	// Test override: drive the raw channel without a live agent process.
	if hook != nil {
		return hook(ctx, method, params)
	}

	if rpc == nil || !alive {
		return nil, errRawConnClosed
	}
	return rpc.CallRaw(ctx, method, params)
}

// probeDeleteSessionCall issues the capability probe's session/delete. It is
// the typed call — session/delete has been stable since schema 1.13 — with the
// same test seam CallRaw offers, because the probe is unit-tested without an
// agent.
func (c *ACPConn) probeDeleteSessionCall(ctx context.Context, sid string) error {
	c.mu.Lock()
	conn := c.conn
	alive := c.alive && c.isAliveLocked()
	hook := c.rawCallFnForTest
	c.mu.Unlock()

	if hook != nil {
		_, err := hook(ctx, "session/delete", map[string]any{"sessionId": sid})
		return err
	}
	if conn == nil || !alive {
		return errRawConnClosed
	}
	_, err := conn.DeleteSession(ctx, acp.DeleteSessionRequest{SessionId: acp.SessionId(sid)})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
	}
	return err
}

// probeForkSessionCall issues the capability probe's session/fork against a
// real session and returns the id of the session it created (empty when the
// agent answered without one).
//
// A real id is required: a made-up id cannot distinguish an implementation from
// a registered stub (see acp_fork_probe.go). The caller passes the session
// session/new just returned, so the source is brand new and empty, and deletes
// the fork afterwards.
func (c *ACPConn) probeForkSessionCall(ctx context.Context, sid string) (string, error) {
	raw, err := c.CallRaw(ctx, "session/fork", map[string]any{
		"sessionId": sid,
		// The request schema marks cwd required. Send the session's own cwd so
		// an agent that validates params still reaches its real handler.
		"cwd": c.probeCwd(),
	})
	if err != nil {
		return "", err
	}
	var resp struct {
		SessionID string `json:"sessionId"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &resp)
	}
	return resp.SessionID, nil
}

// probeCwd returns a workspace path to send with probe requests that require
// one, or "/" when none is known.
//
// cwd is documented on ACPConn as immutable, so it is read without c.mu.
func (c *ACPConn) probeCwd() string {
	if c.cwd == "" {
		return "/"
	}
	return c.cwd
}

// CallExtension sends a documented ACP extension method (name starts with "_")
// over the SDK's own connection. Same liveness rules as CallRaw.
func (c *ACPConn) CallExtension(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	conn := c.conn
	alive := c.alive && c.isAliveLocked()
	hook := c.rawCallFnForTest
	c.mu.Unlock()

	if hook != nil {
		return hook(ctx, method, params)
	}
	if conn == nil || !alive {
		return nil, errRawConnClosed
	}
	raw, err := conn.CallExtension(ctx, method, params)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, rawCallError(err)
	}
	return raw, nil
}

// PromptInFlight reports whether a prompt is currently running on this
// connection. ACPConn sets promptCancel for the duration of Prompt and clears
// it on return, so its presence is the authoritative "a turn is running" signal.
// Satisfies ai.RawRPCTransport; a mid-turn policy whose agent starts a new turn
// when idle (Codex) uses it to decline instead of detaching a ghost turn.
func (c *ACPConn) PromptInFlight() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.promptCancel != nil
}

// ExpectSteerEcho registers a mid-turn injection id so the ACP notification
// layer can recognize the agent's echo of it and emit a steer_boundary event.
// Satisfies ai.SteerEchoTracker.
func (c *ACPConn) ExpectSteerEcho(clientUserMessageID string) {
	c.addPendingSteerID(clientUserMessageID)
}

// ForgetSteerEcho drops a registration for an injection that did not land, so
// a declined steer cannot leave an entry behind for the connection's lifetime.
// Satisfies ai.SteerEchoTracker.
func (c *ACPConn) ForgetSteerEcho(clientUserMessageID string) {
	if clientUserMessageID == "" {
		return
	}
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	delete(c.pendingSteerIDs, clientUserMessageID)
}

// AgentID returns the ID of the agent this connection belongs to.
// c.agent is set once at construction and never mutated, so no lock needed.
// This must NOT acquire c.mu — it is called from the SDK's processNotifications
// goroutine (via ClawBenchACPClient.SessionUpdate → mergeAndSyncCommands →
// connRef.AgentID()), and ensureAliveWithSession holds c.mu during ResumeSession
// and other RPCs. Acquiring c.mu here would deadlock.
func (c *ACPConn) AgentID() string {
	if c.agent != nil {
		return c.agent.ID
	}
	return ""
}

// Agent returns the agent bound to this connection, or nil. The agent pointer is
// immutable once the connection is created, so no lock is needed.
func (c *ACPConn) Agent() *model.Agent {
	return c.agent
}

// BackendID returns the backend identifier of the agent this connection belongs to.
// Used for ACP event mapping to look up backend-specific tool name and input remap tables.
// c.agent is set once at construction and never mutated, so no lock needed.
// This must NOT acquire c.mu — same deadlock risk as AgentID (called from
// mapACPSessionUpdate during notification processing while c.mu is held).
func (c *ACPConn) BackendID() string {
	if c.agent != nil {
		return c.agent.Backend
	}
	return ""
}

// backendSpec returns the registry entry for this connection's backend, or nil.
// Same locking contract as BackendID/AgentID: c.agent is immutable, and
// FindSpecByBackend reads a package-level snapshot.
func (c *ACPConn) backendSpec() *model.BackendSpec {
	if c.agent == nil {
		return nil
	}
	return model.FindSpecByBackend(c.agent.Backend)
}

// IsAlive returns whether the connection is currently alive.
func (c *ACPConn) IsAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.alive && c.isAliveLocked()
}

// markDeadIfCurrent marks the connection dead (alive=false) only if conn is
// still the current active connection. This guards against a stale goroutine
// (a prompt whose connection was superseded by a respawn) clobbering the alive
// flag of a freshly respawned connection. Without this guard, the old prompt's
// error path would set alive=false after spawnLocked had already set the new
// connection's alive=true, causing the next prompt to treat a healthy process
// as dead and hang in collectCrashDiagnostics.
func (c *ACPConn) markDeadIfCurrent(conn *acp.ClientSideConnection) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == conn {
		c.alive = false
		c.aliveNow.Store(false)
		c.clearBackgroundStateLocked()
	}
}

func (c *ACPConn) clearBackgroundStateLocked() {
	if client := c.client; client != nil {
		client.mu.Lock()
		defer client.mu.Unlock()
		if client.endLifetime != nil {
			client.endLifetime()
		}
		clear(client.backgroundTasks)
		clear(client.finishedTasks)
		clear(client.detachedSubagents)
		clear(client.subagentToolParents)
	}
	c.backgroundTasksRunning.Store(false)
	c.promptBackground.Store(nil)
	c.backgroundSubagentStarted.Store(false)
}

// HasBackgroundWork protects the connection from a history sync that replaces
// its process while known tasks or an adopted route are still live.
func (c *ACPConn) HasBackgroundWork() bool {
	if !c.mu.TryLock() {
		return true
	}
	defer c.mu.Unlock()
	if c.client == nil {
		return false
	}
	client := c.client
	if !client.mu.TryLock() {
		return true
	}
	defer client.mu.Unlock()
	return client.hasBackgroundWorkLocked()
}

func (client *ClawBenchACPClient) hasBackgroundWorkLocked() bool {
	// An ended turn counts until its consumer has written the reply.
	return len(client.backgroundTasks) > 0 || client.backgroundTurnTail != nil
}

// ReserveHistorySync closes the gap between checking for background work and
// closing the process. The caller already owns the service runner.
func (c *ACPConn) ReserveHistorySync() (release func(), ok bool) {
	if !c.mu.TryLock() {
		return nil, false
	}
	defer c.mu.Unlock()
	client := c.client
	if client == nil {
		return func() {}, true
	}
	if !client.mu.TryLock() {
		return nil, false
	}
	defer client.mu.Unlock()
	if client.historySyncReserved || client.hasBackgroundWorkLocked() {
		return nil, false
	}
	client.historySyncReserved = true
	return func() {
		client.mu.Lock()
		client.historySyncReserved = false
		client.mu.Unlock()
	}, true
}

// GetClient returns the ClawBenchACPClient for this connection.
func (c *ACPConn) GetClient() *ClawBenchACPClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.client
}

// ReportedModelFromNewSession returns the model id the agent reported as its own
// current one in the pending NewSessionResponse, or "" when there is none.
//
// Read-only and non-consuming on purpose: the response is consumed exactly once
// by the turn's own extractSessionState, which is what populates the capability
// registry and the per-connection current model. A caller that needs the value
// BEFORE the turn runs (the self-test, to name the model it is about to
// exercise) must not steal that response, since then the registry would never
// learn the model list at all.
func (c *ACPConn) ReportedModelFromNewSession() string {
	c.mu.Lock()
	resp := c.lastNewSessionResp
	c.mu.Unlock()
	if resp == nil {
		return ""
	}
	if state := extractACPModelList(resp); state != nil {
		return state.CurrentModelID
	}
	return ""
}

// GetAndClearNewSessionResp returns the last NewSessionResponse and clears it.
func (c *ACPConn) GetAndClearNewSessionResp() *acp.NewSessionResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := c.lastNewSessionResp
	c.lastNewSessionResp = nil
	return resp
}

// GetAndClearResumeSessionResp returns the last ResumeSessionResponse and clears it.
func (c *ACPConn) GetAndClearResumeSessionResp() *acp.ResumeSessionResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := c.lastResumeSessionResp
	c.lastResumeSessionResp = nil
	return resp
}

// GetAndClearLoadSessionResp returns the last LoadSessionResponse and clears it.
func (c *ACPConn) GetAndClearLoadSessionResp() *acp.LoadSessionResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := c.lastLoadSessionResp
	c.lastLoadSessionResp = nil
	return resp
}

// ClearLoadSessionActive sets loadSessionActive to false after the handler
// has read the replay buffer.
func (c *ACPConn) ClearLoadSessionActive() {
	c.loadSessionActive.Store(false)
}

// SyncLoadSession 强制对连接触发一次 LoadSession 回放，即使连接已存活。
// ensureAliveWithSession 对"已存活+有 acpSID"的连接会提前返回，因此同步场景
// 必须显式回放以获取外部最新历史。回放通知被收集到 load 缓冲供调用方持久化。
// 若 loadSessionActive 已为 true（GetOrCreateConnForLoad 刚在全新连接上触发过
// LoadSession），则跳过，避免重复回放。
func (c *ACPConn) SyncLoadSession(ctx context.Context, cwd, acpSID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loadSessionActive.Load() {
		return nil
	}
	c.loadSessionActive.Store(true)
	loadCtx, loadCancel := context.WithTimeout(ctx, 60*time.Second)
	defer loadCancel()
	loadResp, err := c.conn.LoadSession(loadCtx, acp.LoadSessionRequest{
		SessionId: acp.SessionId(acpSID),
		Cwd:       cwd,
		// Fourth injection site (see mcpServersForSession). Held under c.mu,
		// which is fine: the helper only touches model.GetAgent (agentsMu) and
		// the capability registry (its own lock), never the pool.
		McpServers: c.mcpServersForSession(),
	})
	if err != nil {
		c.alive = false
		c.aliveNow.Store(false)
		c.loadSessionActive.Store(false)
		return fmt.Errorf("acp: session/load: %w", err)
	}
	c.acpSID = acpSID
	c.lastLoadSessionResp = &loadResp
	c.lastUsed = time.Now()
	// This path also re-establishes the session with the current servers, so it
	// must record the version too — otherwise the next ensureAliveWithSession
	// would see a mismatch and reconnect for nothing.
	c.mcpVersion = c.mcpPolicyVersion()
	c.providerVersion = model.ProviderEnvVersion(c.agent.ID)
	slog.Info("acp conn: SyncLoadSession replay completed", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
	return nil
}

// SetLoadSessionActiveForTest 设置 loadSessionActive，用于测试跳过真实 RPC。
func (c *ACPConn) SetLoadSessionActiveForTest(v bool) {
	c.loadSessionActive.Store(v)
}

// GetCurrentModeID returns the session's current mode ID.
func (c *ACPConn) GetCurrentModeID() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.currentModeID
}

// SetCurrentModeID sets the session's current mode ID.
func (c *ACPConn) SetCurrentModeID(modeID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.currentModeID = modeID
}

// GetCurrentThinkingEffortID returns the session's current thinking effort ID.
func (c *ACPConn) GetCurrentThinkingEffortID() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.currentThinkingEffortID
}

// SetCurrentThinkingEffortID sets the session's current thinking effort ID.
func (c *ACPConn) SetCurrentThinkingEffortID(effortID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.currentThinkingEffortID = effortID
}

// GetCurrentModelID returns the session's current model ID.
func (c *ACPConn) GetCurrentModelID() string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.currentModelID
}

// SetCurrentModelID sets the session's current model ID.
func (c *ACPConn) SetCurrentModelID(modelID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.currentModelID = modelID
}

// ---------------------------------------------------------------------------
// Generalized selection accessors — unified pattern for mode/thought_level/model
// ---------------------------------------------------------------------------

// categoryToField maps generalized categories to their legacy field accessors.
// For well-known categories, the legacy fields remain the canonical source.

// UpdateCachedCurrent updates the current selection for the given category.
// For well-known categories ("mode", "thought_level", "model"), this delegates
// to the existing legacy field for backward compatibility. For other categories,
// it uses the currentSelections map.
// Called from the SDK notification goroutine — uses stateMu, never c.mu.
func (c *ACPConn) UpdateCachedCurrent(category, value string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	switch category {
	case "mode":
		c.currentModeID = value
	case "thought_level":
		c.currentThinkingEffortID = value
	case "model":
		c.currentModelID = value
	default:
		if c.currentSelections == nil {
			c.currentSelections = make(map[string]string)
		}
		c.currentSelections[category] = value
	}
}

// GetCurrentSelection returns the current selection value for the given category.
// For well-known categories, it reads from the legacy field. For other categories,
// it reads from the currentSelections map.
func (c *ACPConn) GetCurrentSelection(category string) string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	switch category {
	case "mode":
		return c.currentModeID
	case "thought_level":
		return c.currentThinkingEffortID
	case "model":
		return c.currentModelID
	default:
		if c.currentSelections == nil {
			return ""
		}
		return c.currentSelections[category]
	}
}

// SetExtraConfigOptions replaces the session's generic config options (see
// ExtraConfigOption). Called when a session is created/resumed/loaded, i.e.
// whenever the agent re-states what it offers.
//
// The agent-reported current value is adopted ONLY when this session has no pick
// of its own yet: on a resume the agent reports what IT thinks the value is, and
// that must not overwrite a toggle the user flipped in this process (the same
// rule the mode/effort caches follow).
func (c *ACPConn) SetExtraConfigOptions(extras []ExtraConfigOption) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.extraConfigOptions = extras
	c.extraConfigOptionsKnown = true
	if c.currentSelections == nil {
		c.currentSelections = make(map[string]string)
	}
	live := make(map[string]bool, len(extras))
	for _, e := range extras {
		live[e.ConfigID] = true
		if e.CurrentID != "" && c.currentSelections[e.ConfigID] == "" {
			c.currentSelections[e.ConfigID] = e.CurrentID
		}
	}
	// A pick for an option the agent no longer offers is meaningless. Keeping it
	// would make the toggle come back "on" for a model that never had it (the
	// agent would report its own "off" and the stale pick would win).
	for id := range c.currentSelections {
		if !live[id] {
			delete(c.currentSelections, id)
		}
	}
}

// UpsertExtraConfigOption merges ONE agent-reported option into the session's
// generic list (the config_option_update notification path).
//
// Unlike SetExtraConfigOptions this ADOPTS the agent's current value even when
// the user picked something else: the notification is the agent stating what it
// is actually running now (after accepting, rewriting, or refusing a pick), so
// it is the correction path for an optimistic UI update.
func (c *ACPConn) UpsertExtraConfigOption(extra ExtraConfigOption) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.extraConfigOptionsKnown = true
	if c.currentSelections == nil {
		c.currentSelections = make(map[string]string)
	}
	for i := range c.extraConfigOptions {
		if c.extraConfigOptions[i].ConfigID != extra.ConfigID {
			continue
		}
		// An update usually carries only id + current value; keep the labels
		// and value list learned earlier rather than blanking the picker.
		if extra.Name == "" {
			extra.Name = c.extraConfigOptions[i].Name
		}
		if extra.Description == "" {
			extra.Description = c.extraConfigOptions[i].Description
		}
		if len(extra.Values) == 0 {
			extra.Values = c.extraConfigOptions[i].Values
		}
		c.extraConfigOptions[i] = extra
		if extra.CurrentID != "" {
			c.currentSelections[extra.ConfigID] = extra.CurrentID
		}
		return
	}
	// The agent started offering an option it had not advertised before.
	c.extraConfigOptions = append(c.extraConfigOptions, extra)
	if extra.CurrentID != "" {
		c.currentSelections[extra.ConfigID] = extra.CurrentID
	}
}

// HasExtraConfigOptions reports whether the agent has ever advertised generic
// options for this session. A true result with an EMPTY list means "it used to
// offer one and no longer does" — clients must still be told, so the toggle
// disappears instead of offering a choice the agent would reject.
func (c *ACPConn) HasExtraConfigOptions() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.extraConfigOptionsKnown
}

// GetExtraConfigOptions returns the session's generic config options with the
// CURRENT value resolved from this session. Returns nil when the agent
// advertised none (e.g. a model that does not support the option).
func (c *ACPConn) GetExtraConfigOptions() []ExtraConfigOption {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if len(c.extraConfigOptions) == 0 {
		if c.extraConfigOptionsKnown {
			// Non-nil so "the list became empty" survives serialization as []
			// rather than null (a null payload is indistinguishable from "no
			// data" and would be dropped by the hub).
			return []ExtraConfigOption{}
		}
		return nil
	}
	out := make([]ExtraConfigOption, len(c.extraConfigOptions))
	copy(out, c.extraConfigOptions)
	for i := range out {
		if cur := c.currentSelections[out[i].ConfigID]; cur != "" {
			out[i].CurrentID = cur
		}
	}
	return out
}

// HasCurrentChanged checks if the given value differs from the session's current
// selection for the specified category.
// Called from the SDK notification goroutine — uses stateMu, never c.mu.
func (c *ACPConn) HasCurrentChanged(category, value string) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	var current string
	switch category {
	case "mode":
		current = c.currentModeID
	case "thought_level":
		current = c.currentThinkingEffortID
	case "model":
		current = c.currentModelID
	default:
		if c.currentSelections != nil {
			current = c.currentSelections[category]
		}
	}
	return current != value
}

// SetCachedPlanState caches the plan state from a plan_update event.
// Called from the SDK notification goroutine — uses stateMu, never c.mu
// (see ACPConn.stateMu for why c.mu would deadlock).
func (c *ACPConn) SetCachedPlanState(state *PlanState) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.cachedPlanState = state
}

// GetCachedPlanState returns the cached plan state.
func (c *ACPConn) GetCachedPlanState() *PlanState {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.cachedPlanState
}

// SetCachedTeamState caches the latest Agent Team snapshot. Passing nil clears
// it (used when the team is deleted). Called from the SDK notification
// goroutine — uses stateMu, never c.mu (see ACPConn.stateMu for why c.mu would
// deadlock).
func (c *ACPConn) SetCachedTeamState(state *TeamState) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.cachedTeamState = state
}

// GetCachedTeamState returns the cached Agent Team snapshot (nil when none).
func (c *ACPConn) GetCachedTeamState() *TeamState {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.cachedTeamState
}

// SetMemberToolCallID records the Agent spawn tool-call id for a team member,
// so member content frames (which carry only the member name) can be grouped
// under the Agent card. Called from the SDK notification goroutine — leaf lock
// only (stateMu).
func (c *ACPConn) SetMemberToolCallID(memberName, toolCallID string) {
	if memberName == "" || toolCallID == "" {
		return
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.memberToolCallIDs == nil {
		c.memberToolCallIDs = make(map[string]string)
	}
	c.memberToolCallIDs[memberName] = toolCallID
}

// MemberToolCallID returns the Agent spawn tool-call id for a team member, or
// "" when unknown. Guarded by stateMu (leaf lock).
func (c *ACPConn) MemberToolCallID(memberName string) string {
	if memberName == "" {
		return ""
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.memberToolCallIDs[memberName]
}

// MemberNameForToolCallID is the reverse join: the team member whose Agent
// spawn frame used this tool-call id, or "" when the id is not a member spawn
// card. Guarded by stateMu (leaf lock).
//
// Needed because a member frame does not always carry the member name: a
// resumed session's replayed frames can keep the parent link while losing the
// `memberEvent` key. Without the name the frontend cannot fold the frame into
// the member's group and renders it flat in the lead's timeline.
func (c *ACPConn) MemberNameForToolCallID(toolCallID string) string {
	if toolCallID == "" {
		return ""
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for name, id := range c.memberToolCallIDs {
		if id == toolCallID {
			return name
		}
	}
	return ""
}

// SetCachedUsageState caches the usage state from a usage_update event.
// Called from the SDK notification goroutine — uses stateMu, never c.mu.
func (c *ACPConn) SetCachedUsageState(state *UsageState) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.cachedUsageState = state
}

// noteCompactionReported marks this turn's compaction as reported and drops any
// pending retry.
//
// Every path that successfully delivers compact_detected must call this rather
// than setting compactReported directly: a usage-drop detection may already be
// pending when another path (tool call / _meta / text) wins the race, and
// leaving the flag set would make the next usage_update report the SAME
// compaction a second time.
func (c *ACPConn) noteCompactionReported() {
	c.compactReported.Store(true)
	c.compactDropPending.Store(false)
}

// ClearCompactionState forgets everything known about this turn's compaction.
// Called at the start of every turn (each compaction gets its own report) and
// when the agent reports a cancelled/limit-reached compaction (nothing was
// rewritten, so there is nothing to report).
func (c *ACPConn) ClearCompactionState() {
	c.compactReported.Store(false)
	c.compactDropPending.Store(false)
}

// GetCachedUsageState returns the cached usage state.
func (c *ACPConn) GetCachedUsageState() *UsageState {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.cachedUsageState
}

// mergeMetaExtraction accumulates per-agent _meta extensions observed during
// the turn. Safe to call from the ACP notification goroutine (dedicated
// metaMu, never c.mu).
//
// Also records the notification's requestId into the current turn's observed-id
// set, which becomes the replay baseline when the turn completes. Callers must
// only reach here for GENUINE notifications: a notification already classified
// as a replay (isReplayedTurnMeta) must not contribute its id, or the baseline
// would grow to include the previous turn's ids and start filtering the live
// stream.
func (c *ACPConn) mergeMetaExtraction(ext *MetaExtraction) {
	if ext == nil {
		return
	}
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if ext.Trace != nil {
		if c.turnRequestIDs == nil {
			c.turnRequestIDs = make(map[string]struct{})
		}
		if rid := ext.Trace.RequestID; rid != "" {
			c.turnRequestIDs[rid] = struct{}{}
		}
	}
	// A per-call usage notification may be re-delivered; count each call once.
	// The identity is recorded even when the counters are zero, so a retried
	// call cannot contribute twice after a later informative one arrives.
	if ext.Usage != nil && ext.Usage.Accumulate && ext.Usage.CallID != "" {
		if c.metaCallSeen == nil {
			c.metaCallSeen = make(map[string]struct{})
		}
		if _, seen := c.metaCallSeen[ext.Usage.CallID]; seen {
			// Still merge the trace/category carried by this notification —
			// only the token counters are a duplicate.
			dup := *ext
			dup.Usage = nil
			if c.metaAccum == nil {
				c.metaAccum = &MetaExtraction{}
			}
			metaMergeExtraction(c.metaAccum, &dup)
			return
		}
		c.metaCallSeen[ext.Usage.CallID] = struct{}{}
	}
	if c.metaAccum == nil {
		c.metaAccum = &MetaExtraction{}
	}
	metaMergeExtraction(c.metaAccum, ext)
}

// getAndClearMetaAccum returns the accumulated _meta extensions and resets the
// accumulator for the next turn.
func (c *ACPConn) getAndClearMetaAccum() *MetaExtraction {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	acc := c.metaAccum
	c.metaAccum = nil
	c.metaCallSeen = nil
	return acc
}

// peekMetaAccumUsage returns the accumulated turn-level token counters without
// clearing the accumulator. Callers use it to classify a turn (see
// looksLikeAgentNoRun) before the metadata event consumes the accumulation.
func (c *ACPConn) peekMetaAccumUsage() (input, output, total int) {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.metaAccum == nil || c.metaAccum.Usage == nil {
		return 0, 0, 0
	}
	u := c.metaAccum.Usage
	return u.InputTokens, u.OutputTokens, u.TotalTokens
}

// peekMetaAccumCredit returns the turn-cumulative credit consumed so far,
// without clearing the accumulator.
//
// The live usage_update payload reports this instead of the current frame's own
// figure so the session panel and the ledger (which stores the turn SUM) agree.
// Reading the accumulator rather than summing the frame's credit is also what
// makes the cost-only paths (generation tools, team-member turns) visible: they
// carry credit but no usage block, and their amount is folded in by
// mergeMetaExtraction before this is read.
func (c *ACPConn) peekMetaAccumCredit() float64 {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.metaAccum == nil {
		return 0
	}
	return c.metaAccum.CreditTotal()
}

// getLastCompletedRequestID returns the canonical (first-seen) requestId of the
// most recently completed successful turn, or "" when no turn has completed yet
// on this connection (first prompt, or a freshly respawned connection). Safe to
// call from the ACP notification goroutine (metaMu, never c.mu).
//
// This is the value persisted as the message's trace identity / shown in logs.
// For the replay decision use isCompletedTurnRequestID, which consults the
// turn's full requestId set — a turn may carry more than one (see
// lastCompletedRequestIDs).
func (c *ACPConn) getLastCompletedRequestID() string {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	return c.lastCompletedRequestID
}

// isCompletedTurnRequestID reports whether rid was observed during the most
// recently completed successful turn.
//
// The replay filter must ask this, not "rid == the canonical id": a CodeBuddy
// turn can emit several requestIds (one per model generation / message group),
// so comparing against a single value misses replays carrying any of the
// turn's other ids. Measured on production transcripts: 13.8% of turns carry
// two or more ids. See lastCompletedRequestIDs for the incident.
//
// An empty rid is never a match (a chunk without trace identity cannot be
// attributed to a turn).
// isCurrentTurnRequestID reports whether rid was already seen during the turn
// that is running now.
//
// It is what keeps the replay filter from eating real output: a chunk whose id
// the CURRENT turn has already used belongs to this turn by definition, so it
// must never be classified as a replay of the previous one. CodeBuddy reuses
// request ids across turns (the agent-initiated drain turn does it by design),
// and a mid-reply chunk carrying a reused id used to be dropped as "stale" —
// the reply then lost that stretch on screen AND in the database, because the
// accumulator reads the same filtered stream.
func (c *ACPConn) isCurrentTurnRequestID(rid string) bool {
	if rid == "" {
		return false
	}
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	_, ok := c.turnRequestIDs[rid]
	return ok
}

func (c *ACPConn) isCompletedTurnRequestID(rid string) bool {
	if rid == "" {
		return false
	}
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if rid == c.adoptedTurnRequestID {
		// An agent-initiated turn reuses the previous turn's requestId, so
		// membership in the baseline says nothing about it being stale. It is
		// the turn we are consuming right now — let it through.
		return false
	}
	_, ok := c.lastCompletedRequestIDs[rid]
	return ok
}

// noteAdoptedTurnRequestID marks rid as belonging to a turn the agent started on
// its own, so the replay filter lets its frames through (see
// adoptedTurnRequestID).
func (c *ACPConn) noteAdoptedTurnRequestID(rid string) {
	if rid == "" {
		return
	}
	c.metaMu.Lock()
	c.adoptedTurnRequestID = rid
	c.metaMu.Unlock()
}

// clearAdoptedTurnRequestID drops the marker once that turn is over. Only the
// matching id is cleared, so a newer turn's marker cannot be wiped by an older
// turn's cleanup.
func (c *ACPConn) clearAdoptedTurnRequestID(rid string) {
	c.metaMu.Lock()
	if c.adoptedTurnRequestID == rid {
		c.adoptedTurnRequestID = ""
	}
	c.metaMu.Unlock()
}

// resetTurnRequestIDs drops the current turn's observed-id set. Called at the
// start of every prompt so the set describes one turn only — otherwise ids from
// earlier turns would accumulate and the baseline would eventually match
// unrelated turns' chunks. Safe to call from the prompt goroutine (metaMu,
// never c.mu).
func (c *ACPConn) resetTurnRequestIDs() {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	c.turnRequestIDs = nil
}

// setLastCompletedRequestID promotes the current turn's observed requestIds to
// the completed-turn baseline consulted by isCompletedTurnRequestID, and resets
// the per-turn set for the next turn.
//
// rid is the turn's canonical requestId (persisted / logged). It is unioned
// with the ids accumulated during the turn so the baseline covers every id the
// turn used, not just the one the accumulator happened to keep first.
//
// A turn that produced no requestId at all (rid == "" and nothing recorded)
// leaves the previous baseline untouched: an id-less turn must not wipe the
// filter's knowledge of the last identified turn.
func (c *ACPConn) setLastCompletedRequestID(rid string) {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	ids := c.turnRequestIDs
	c.turnRequestIDs = nil
	if rid != "" {
		if ids == nil {
			ids = make(map[string]struct{}, 1)
		}
		ids[rid] = struct{}{}
	}
	if len(ids) == 0 {
		// Nothing observed this turn — keep the previous baseline so a turn
		// without trace identity cannot disable the filter.
		return
	}
	c.lastCompletedRequestIDs = ids
	if rid != "" {
		c.lastCompletedRequestID = rid
	}
}

// addPendingSteerID records a mid-turn injection id this host just issued, so
// the boundary observer can recognize its echo on the wire. Safe to call from
// the steer caller goroutine (metaMu, never c.mu).
func (c *ACPConn) addPendingSteerID(id string) {
	if id == "" {
		return
	}
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.pendingSteerIDs == nil {
		c.pendingSteerIDs = make(map[string]struct{})
	}
	c.pendingSteerIDs[id] = struct{}{}
}

// claimPendingSteerID reports whether id belongs to an injection this host
// issued, consuming it so a replayed/broadcast duplicate cannot fire a second
// boundary. Called from the ACP notification goroutine.
func (c *ACPConn) claimPendingSteerID(id string) bool {
	if id == "" {
		return false
	}
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if _, ok := c.pendingSteerIDs[id]; !ok {
		return false
	}
	delete(c.pendingSteerIDs, id)
	return true
}

// wrapperToolCallIDCapacity bounds wrapperToolCallIDs. Wrapper frames only
// occur for plugin/MCP tools, so a handful is the steady state; the bound only
// exists so a pathological agent cannot grow the set for the whole session.
const wrapperToolCallIDCapacity = 32

// noteDroppedWrapperToolCallID remembers that the tool_call frame `id` was
// dropped as an envelope wrapper, so its later tool_call_update frames (which
// normally carry no title) can be recognized and dropped too. Called from the
// ACP notification goroutine — uses stateMu, never c.mu.
func (c *ACPConn) noteDroppedWrapperToolCallID(id string) {
	if id == "" {
		return
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.wrapperToolCallIDs == nil {
		c.wrapperToolCallIDs = make(map[string]struct{}, wrapperToolCallIDCapacity)
	}
	if _, ok := c.wrapperToolCallIDs[id]; ok {
		return
	}
	// Evict the oldest entries first once full.
	for len(c.wrapperToolCallOrder) >= wrapperToolCallIDCapacity {
		oldest := c.wrapperToolCallOrder[0]
		c.wrapperToolCallOrder = c.wrapperToolCallOrder[1:]
		delete(c.wrapperToolCallIDs, oldest)
	}
	c.wrapperToolCallIDs[id] = struct{}{}
	c.wrapperToolCallOrder = append(c.wrapperToolCallOrder, id)
}

// isDroppedWrapperToolCallID reports whether `id` belongs to a tool_call frame
// that was dropped as an envelope wrapper, so its updates must be dropped too.
// Called from the ACP notification goroutine — uses stateMu, never c.mu.
//
// Deliberately NOT one-shot: the bridge sends a whole update stream (pending →
// in_progress → completed) under the wrapper's id, and consuming the id on the
// first update would let the remaining ones re-materialize the ghost card.
// Release happens when that stream terminates — see forgetDroppedWrapperToolCallID
// — with the FIFO bound as the backstop for a wrapper that never terminates.
func (c *ACPConn) isDroppedWrapperToolCallID(id string) bool {
	if id == "" {
		return false
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	_, ok := c.wrapperToolCallIDs[id]
	return ok
}

// forgetDroppedWrapperToolCallID releases an id remembered by
// noteDroppedWrapperToolCallID. Called once the wrapper's update stream has
// reached a terminal status. Called from the ACP notification goroutine — uses
// stateMu, never c.mu.
func (c *ACPConn) forgetDroppedWrapperToolCallID(id string) {
	if id == "" {
		return
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if _, ok := c.wrapperToolCallIDs[id]; !ok {
		return
	}
	delete(c.wrapperToolCallIDs, id)
	for i, v := range c.wrapperToolCallOrder {
		if v == id {
			c.wrapperToolCallOrder = append(c.wrapperToolCallOrder[:i], c.wrapperToolCallOrder[i+1:]...)
			break
		}
	}
}

// getMetaAccum returns the accumulated _meta extensions without clearing.
func (c *ACPConn) getMetaAccum() *MetaExtraction {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	return c.metaAccum
}

// SetAutoApprove enables or disables hands-off mode for this connection.
func (c *ACPConn) SetAutoApprove(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.autoApprove = enabled
}

// IsAutoApprove returns whether hands-off mode is enabled.
func (c *ACPConn) IsAutoApprove() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.autoApprove
}

// IsConfigUnsupported reports whether the agent has rejected a config ID as unknown.
func (c *ACPConn) IsConfigUnsupported(configID string) bool {
	c.lastSetConfigMu.Lock()
	defer c.lastSetConfigMu.Unlock()
	return c.unsupportedConfigs != nil && c.unsupportedConfigs[configID]
}

// shouldSetConfig returns true if the config value has changed since the last
// successful set AND the config is not marked as unsupported by the agent.
func (c *ACPConn) shouldSetConfig(configID, value string) bool {
	c.lastSetConfigMu.Lock()
	defer c.lastSetConfigMu.Unlock()
	if c.unsupportedConfigs != nil && c.unsupportedConfigs[configID] {
		return false
	}
	switch configID {
	case "model":
		return c.lastSetModel != value
	case "thinkingEffort":
		return c.lastSetEffort != value
	case "mode":
		return c.lastSetMode != value
	default:
		if c.lastSetConfigs == nil {
			return true // No previous value recorded
		}
		return c.lastSetConfigs[configID] != value
	}
}

// markConfigSet records that a config value was successfully sent.
func (c *ACPConn) markConfigSet(configID, value string) {
	c.lastSetConfigMu.Lock()
	defer c.lastSetConfigMu.Unlock()
	switch configID {
	case "model":
		c.lastSetModel = value
	case "thinkingEffort":
		c.lastSetEffort = value
	case "mode":
		c.lastSetMode = value
	default:
		if c.lastSetConfigs == nil {
			c.lastSetConfigs = make(map[string]string)
		}
		c.lastSetConfigs[configID] = value
	}
}

// resetLastSetConfig clears cached config values (called on respawn).
func (c *ACPConn) resetLastSetConfig() {
	c.lastSetConfigMu.Lock()
	defer c.lastSetConfigMu.Unlock()
	c.lastSetModel = ""
	c.lastSetEffort = ""
	c.lastSetMode = ""
	c.lastSetConfigs = nil
	c.unsupportedConfigs = nil
}

func (c *ACPConn) UpdateCachedCurrentModel(modelID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.currentModelID = modelID
}

func (c *ACPConn) UpdateCachedCurrentMode(modeID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.currentModeID = modeID
}

func (c *ACPConn) UpdateCachedCurrentThinkingEffort(effortID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.currentThinkingEffortID = effortID
}

// SetEstablishingSession marks whether a session is currently being created or
// re-attached (spawn → new/resume/load → config re-apply).
//
// While it is true the agent may announce ITS OWN persisted config — most
// notably the default permission mode it had on disk — before we have re-sent
// the user's choice. Those announcements are not user intent and are ignored
// entirely (neither the session cache nor the client may adopt them): the
// user's choice was already pre-applied or read from the DB, reapply re-sends
// it, and EmitSessionStateEvents publishes the settled state right after
// establishment.
//
// Lock-free on purpose: it is read from the SDK notification goroutine, which
// must never take c.mu (an RPC holds it while draining notifications).
func (c *ACPConn) SetEstablishingSession(v bool) {
	c.establishingSession.Store(v)
}

// IsEstablishingSession reports whether SetEstablishingSession(true) is in
// effect. See SetEstablishingSession for why this exists.
func (c *ACPConn) IsEstablishingSession() bool {
	return c.establishingSession.Load()
}

// SetCachedModeState updates the session's current mode ID and registers
// available modes in the agent capability registry.
func (c *ACPConn) SetCachedModeState(state *ModeState) {
	if state == nil {
		return
	}
	agentID := c.AgentID()
	c.stateMu.Lock()
	c.currentModeID = state.CurrentModeID
	c.stateMu.Unlock()
	if agentID != "" && len(state.AvailableModes) > 0 {
		GetAgentCapabilityRegistry().UpdateModes(agentID, state.AvailableModes, c.CapabilityOrigin())
	}
}

// SetCachedConfigState registers the config option state in the agent capability
// registry and, when nothing else describes this session's mode yet, seeds the
// session cache from the state's current value.
//
// The registry receives the OPTIONS only: a current value is session-scoped
// (see SessionConfigState), so it goes to this connection, never into the
// shared agent entry.
func (c *ACPConn) SetCachedConfigState(state *ConfigOptionState) {
	if state == nil {
		return
	}
	agentID := c.AgentID()
	if agentID == "" {
		return
	}
	reg := GetAgentCapabilityRegistry()
	if !reg.HasAvailableModes(agentID) {
		if derived := modeStateFromConfigState(state); derived != nil && len(derived.AvailableModes) > 0 {
			reg.UpdateModes(agentID, derived.AvailableModes, c.CapabilityOrigin())
			c.stateMu.Lock()
			if c.currentModeID == "" {
				c.currentModeID = derived.CurrentModeID
			}
			c.stateMu.Unlock()
		}
	}
	stored := *state
	stored.CurrentID = ""
	reg.UpdateConfigState(agentID, &stored, c.CapabilityOrigin())
}

// SetCachedThinkingEffortState updates the session's current thinking effort ID
// and registers available levels in the agent capability registry.
func (c *ACPConn) SetCachedThinkingEffortState(state *ThinkingEffortState) {
	if state == nil {
		return
	}
	agentID := c.AgentID()
	c.stateMu.Lock()
	c.currentThinkingEffortID = state.CurrentID
	c.stateMu.Unlock()
	if agentID != "" && len(state.AvailableLevels) > 0 {
		GetAgentCapabilityRegistry().UpdateThinkingEfforts(agentID, state.AvailableLevels, c.CapabilityOrigin())
	}
}

// SetCachedModelListState updates the session's current model ID
// and registers available models in the agent capability registry.
func (c *ACPConn) SetCachedModelListState(state *ModelListState) {
	if state == nil {
		return
	}
	agentID := c.AgentID()
	c.stateMu.Lock()
	c.currentModelID = state.CurrentModelID
	c.stateMu.Unlock()
	if agentID != "" && len(state.Models) > 0 {
		GetAgentCapabilityRegistry().UpdateModels(agentID, state.Models, c.CapabilityOrigin())
	}
}

// HasNewAvailableModes delegates to AgentCapabilityRegistry.
func (c *ACPConn) HasNewAvailableModes(newModes []ModeDef) bool {
	c.mu.Lock()
	agentID := ""
	if c.agent != nil {
		agentID = c.agent.ID
	}
	c.mu.Unlock()
	return GetAgentCapabilityRegistry().HasNewAvailableModes(agentID, newModes)
}

// HasCurrentModeChanged checks if the given modeId differs from the session's current mode.
func (c *ACPConn) HasCurrentModeChanged(modeID string) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.currentModeID != modeID
}

// HasCurrentThinkingEffortChanged checks if the given effortId differs from the session's current thinking effort.
func (c *ACPConn) HasCurrentThinkingEffortChanged(effortID string) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.currentThinkingEffortID != effortID
}

// IsModeAvailable delegates to AgentCapabilityRegistry.
func (c *ACPConn) IsModeAvailable(modeID string) bool {
	c.mu.Lock()
	agentID := ""
	if c.agent != nil {
		agentID = c.agent.ID
	}
	c.mu.Unlock()
	return GetAgentCapabilityRegistry().IsModeAvailable(agentID, modeID)
}

// HasNewAvailableThinkingEfforts delegates to AgentCapabilityRegistry.
func (c *ACPConn) HasNewAvailableThinkingEfforts(newLevels []ThinkingEffortDef) bool {
	c.mu.Lock()
	agentID := ""
	if c.agent != nil {
		agentID = c.agent.ID
	}
	c.mu.Unlock()
	return GetAgentCapabilityRegistry().HasNewAvailableThinkingEfforts(agentID, newLevels)
}

// HasNewAvailableModels delegates to AgentCapabilityRegistry.
func (c *ACPConn) HasNewAvailableModels(newModels []model.AgentModel) bool {
	c.mu.Lock()
	agentID := ""
	if c.agent != nil {
		agentID = c.agent.ID
	}
	c.mu.Unlock()
	return GetAgentCapabilityRegistry().HasNewAvailableModels(agentID, newModels)
}

// ProcessPID returns the PID of the agent subprocess, or 0 if none.
func (c *ACPConn) ProcessPID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil && c.cmd.Process != nil {
		return c.cmd.Process.Pid
	}
	return 0
}

// reapProcess kills the given agent process group and reaps it exactly once,
// bounded by crashDiagWaitTimeout. procMu serializes every kill+reap so only
// one goroutine ever waits on a given process at a time — concurrent
// exec.Cmd.Wait() on the same Cmd is unsafe and can deadlock (idle sweep vs.
// new prompt). It deliberately uses Process.Wait (via waitProcessExitOnce),
// NOT exec.Cmd.Wait, so it never blocks on the stderr-copy goroutine that a
// surviving descendant (e.g. an MCP server) can keep alive indefinitely.
//
// oldFilter must be the stdout filter belonging to oldCmd (not the connection's
// current c.stdoutFilter). The caller captures it while holding c.mu so the
// reap never closes the freshly respawned process's filter during the
// idle-sweep vs. new-prompt race.
//
// Must NOT be called with c.mu held (it blocks up to crashDiagWaitTimeout).
func (c *ACPConn) reapProcess(oldCmd *exec.Cmd, oldFilter *acpStdoutFilter) {
	if oldCmd == nil || oldCmd.Process == nil {
		return
	}
	c.procMu.Lock()
	defer c.procMu.Unlock()

	// Close the old process's stdout filter (already disowned from the
	// connection by the caller) to unblock pending reads on its pipe so the
	// reaped process's I/O goroutines can settle.
	if oldFilter != nil {
		oldFilter.Close()
	}
	// Kill the entire process group (npx + child processes) so the pipes are
	// closed once every descendant exits.
	killProcessGroup(oldCmd.Process)
	c.waitProcessExitOnce(oldCmd)
	// Close the parent's read end of the child's stderr pipe too. A surviving
	// descendant can hold the write end open, so the drain goroutine feeding
	// the stderrTailBuffer would otherwise stay blocked on Read until that
	// descendant exits. Closing the read end makes it return immediately; the
	// buffer keeps whatever was already copied and stays safe to read after.
	if closeFn, ok := oldCmd.Stderr.(interface{ Close() error }); ok {
		_ = closeFn.Close()
	}
}

// killAndMarkDead kills the agent process and marks the connection as dead,
// but preserves acpSID so ensureAliveWithSession can recover the session via
// LoadSession/ResumeSession on the next prompt. Used by the stall watchdog
// which kills a stuck process but must not cause amnesia on recovery.
// Must NOT be called with c.mu held — use killAndMarkDeadLocked instead.
func (c *ACPConn) killAndMarkDead() {
	c.mu.Lock()
	c.killAndMarkDeadLocked()
	c.mu.Unlock()
}

// killAndMarkDeadLocked kills the agent process and marks the connection as dead,
// preserving acpSID for future ResumeSession recovery.
// Must be called with c.mu held; temporarily releases c.mu during Wait().
func (c *ACPConn) killAndMarkDeadLocked() {
	if c.cmd != nil && c.cmd.Process != nil {
		oldCmd := c.cmd
		oldFilter := c.stdoutFilter
		c.stdoutFilter = nil
		c.stderrCapture = nil
		c.rawRPC = nil
		c.mu.Unlock()
		c.reapProcess(oldCmd, oldFilter)
		c.mu.Lock()
		if c.cmd == oldCmd {
			c.cmd = nil
		}
	}

	c.cmd = nil
	c.conn = nil
	c.clearBackgroundStateLocked()
	c.client = nil
	c.stderrCapture = nil
	c.alive = false
	c.aliveNow.Store(false)
	// Intentionally preserve c.acpSID — ensureAliveWithSession needs it
	// to recover the session via LoadSession/ResumeSession after respawn.
	c.resetLastSetConfig()
}

// markSpawnFailedLocked records that a spawn attempt failed, leaving the
// connection unusable. Must be called with c.mu held, after any partially
// created process/filter has been reaped.
//
// Why this must exist: spawnLocked assigns c.cmd/c.conn/c.client/c.alive/
// c.startedAt only AFTER a successful Initialize. Without this cleanup a failed
// spawn left the PREVIOUS connection's fields in place while c.cmd had already
// been cleared by the kill-old-process step. isAliveLocked() skips the process
// probe when c.cmd is nil, so a stale connection whose Done() had not yet fired
// (the documented "orphaned grandchild holds the stdout write end" case) was
// reported ALIVE — and the next ensureAliveWithSession took its early-return
// branch, reusing a connection that could never serve a prompt.
//
// c.acpSID is deliberately preserved (same as killAndMarkDeadLocked) so the
// next attempt can still recover the session via ResumeSession. startedAt is
// zeroed rather than left stale: crash diagnostics derive uptime from it, and a
// stale value reports the previous process's lifetime for a process that never
// started.
func (c *ACPConn) markSpawnFailedLocked() {
	c.cmd = nil
	c.conn = nil
	c.clearBackgroundStateLocked()
	c.client = nil
	c.stderrCapture = nil
	// Drop the I/O handles too: they belong to the process that just failed to
	// come up. A stale stdin/rawRPC would otherwise point at a dead pipe.
	c.stdoutFilter = nil
	c.stderrCapture = nil
	c.rawRPC = nil
	c.alive = false
	c.aliveNow.Store(false)
	c.startedAt = time.Time{}
}

// close kills the agent process and marks the connection as dead.
// Unlike killAndMarkDead, this clears acpSID because callers (idle sweep,
// pool teardown, RemoveConn) permanently discard the connection.
func (c *ACPConn) close() {
	c.mu.Lock()

	if c.cmd != nil && c.cmd.Process != nil {
		oldCmd := c.cmd
		oldFilter := c.stdoutFilter
		c.stdoutFilter = nil
		c.stderrCapture = nil
		c.rawRPC = nil
		c.mu.Unlock()
		c.reapProcess(oldCmd, oldFilter)
		c.mu.Lock()
		if c.cmd == oldCmd {
			c.cmd = nil
		}
	}

	c.cmd = nil
	c.conn = nil
	c.clearBackgroundStateLocked()
	c.client = nil
	c.stderrCapture = nil
	c.alive = false
	c.aliveNow.Store(false)
	c.acpSID = ""
	c.mu.Unlock()
}

// Close kills the agent process and marks the connection as dead.
// Public alias for close().
func (c *ACPConn) Close() {
	c.close()
}

// deleteACPSession best-effort tells the ACP agent to delete this session via
// session/delete (unstable capability). It only runs when the connection is
// alive, has a known ACP session ID, and the agent is known to implement
// session/delete. Failures are logged, never propagated — the caller must not
// rely on the result.
//
// The gate is the PROBED capability, not the Initialize advertisement (issue
// #707): CodeBuddy implements session/delete while advertising no
// sessionCapabilities at all, so gating on the advertisement means the call was
// never made for it.
func (c *ACPConn) deleteACPSession() {
	c.mu.Lock()
	conn := c.conn
	acpSID := c.acpSID
	alive := c.alive && c.isAliveLocked()
	agentID := ""
	if c.agent != nil {
		agentID = c.agent.ID
	}
	c.mu.Unlock()

	if conn == nil || acpSID == "" || !alive {
		slog.Debug("acp: skip session/delete, connection not usable",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "alive", alive)
		return
	}

	// One settle window for a probe that may still be in flight: the probe is
	// what teaches us CodeBuddy supports this, and a session deleted right after
	// its first turn can beat it by a few hundred milliseconds.
	//
	// This MUST come BEFORE the capability gate. An agent that advertises no
	// sessionCapabilities (CodeBuddy) answers "not supported" until its probe
	// lands, so gating first returned here immediately and the wait — the whole
	// point of the settle window — never ran.
	if GetAgentCapabilityRegistry().DeleteSessionProbePending(agentID) {
		deadline := time.Now().Add(acpDeleteProbeTimeout)
		for time.Now().Before(deadline) && GetAgentCapabilityRegistry().DeleteSessionProbePending(agentID) {
			time.Sleep(50 * time.Millisecond)
		}
	}

	if !GetAgentCapabilityRegistry().GetDeleteSession(agentID) {
		slog.Debug("acp: skip session/delete, agent does not support it (probe and advertisement both say no)",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "agent_id", agentID)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.sendDeleteSession(ctx); err != nil {
		slog.Warn("acp: session/delete failed (best-effort, ignored)",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "error", err)
		return
	}
	slog.Info("acp: session/delete succeeded",
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
}

// sendDeleteSession issues session/delete for this connection's current ACP
// session, WITHOUT consulting the advertised capability.
//
// The capability gate lives in deleteACPSession (the permanent-delete path,
// where a refusal is expected and uninteresting). The state probe needs the
// unconditional form: CodeBuddy implements session/delete but advertises no
// sessionCapabilities at all, so gating there would leak one orphan session per
// refresh (see docs/dev/codebuddy_acp_extensions.md).
//
// Returns an error when the connection cannot serve the call or the agent
// refused it; callers treat that as best-effort.
func (c *ACPConn) sendDeleteSession(ctx context.Context) error {
	c.mu.Lock()
	conn := c.conn
	acpSID := c.acpSID
	alive := c.alive && c.isAliveLocked()
	c.mu.Unlock()

	if conn == nil || acpSID == "" || !alive {
		return fmt.Errorf("acp: connection not usable for session/delete (alive=%v, sid=%q)", alive, acpSID)
	}
	_, err := conn.DeleteSession(ctx, acp.DeleteSessionRequest{
		SessionId: acp.SessionId(acpSID),
	})
	if err != nil {
		return fmt.Errorf("acp: session/delete: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

// SetClientForTest injects a client for testing.
func (c *ACPConn) SetClientForTest(client *ClawBenchACPClient) {
	c.mu.Lock()
	c.client = client
	c.mu.Unlock()
}

// SetSessionMappingForTest injects an ACP session ID for testing.
func (c *ACPConn) SetSessionMappingForTest(_, acpSID string) {
	c.mu.Lock()
	c.acpSID = acpSID
	c.mu.Unlock()
}

// SetAliveForTest marks the connection as alive without spawning a real process.
func (c *ACPConn) SetAliveForTest() {
	pr, pw := io.Pipe()
	conn := acp.NewClientSideConnection(c.client, pw, pr)
	c.mu.Lock()
	c.alive = true
	c.aliveNow.Store(true)
	c.conn = conn
	c.mu.Unlock()
}

// KillProcessForTest kills the agent subprocess tree for integration testing.
//
// It deliberately mirrors what production does when it disposes of a connection
// (reapProcess → killProcessGroup): killing only the direct child is not enough
// for npx-launched agents, whose tree is deeper than one level:
//
//	npm exec pi-acp@latest   ← cmd.Process (direct child)
//	  └── sh -c "pi-acp"
//	        └── node .../pi-acp   ← the actual ACP agent, holds the stdio pipes
//
// Killing just the direct child leaves that grandchild alive holding stdout
// open, so conn.Done() never fires and IsAlive() stays true — which is exactly
// what the ProcessCrash integration tests poll for, hence their 5s timeout.
// The process group is safe to signal because spawnLocked calls
// setProcessGroup (Setsid), making the child a group leader.
//
// This mirrors reapProcess's group kill, but not the rest of teardown: it skips
// oldFilter.Close() and waitProcessExitOnce so the caller can still observe the
// death transition (reaping here would race that observation).
func (c *ACPConn) KillProcessForTest() error {
	c.mu.Lock()
	if c.cmd == nil || c.cmd.Process == nil {
		c.mu.Unlock()
		return fmt.Errorf("acp: no process to kill")
	}
	p := c.cmd.Process
	c.mu.Unlock()
	// killProcessGroup returns nothing, so surface the direct child's signal
	// error — otherwise this always returns nil and a caller asserting on the
	// error (e.g. killConnProcess's require.NoError) checks nothing.
	killProcessGroup(p)
	if err := p.Signal(syscall.Signal(0)); err != nil {
		// ESRCH means it is gone, which is the goal. Any other error is real.
		if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	return nil
}

// SetListSessionsFnForTest overrides the ListSessions implementation for testing.
// If fn is non-nil, it is called instead of the real ACP JSON-RPC call.
func (c *ACPConn) SetListSessionsFnForTest(fn func(ctx context.Context, cursor *string) ([]acp.SessionInfo, *string, error)) {
	c.mu.Lock()
	c.listSessionsFn = fn
	c.mu.Unlock()
}

// SetConfigOptionFnForTest overrides the SetSessionConfigOption RPC for testing.
// If fn is non-nil, it is called (with the resolved wire config id) instead of
// the real ACP JSON-RPC call. Production code must not use this.
func (c *ACPConn) SetConfigOptionFnForTest(fn func(ctx context.Context, acpSessionID, configID, value string) error) {
	c.mu.Lock()
	c.setConfigOptionFn = fn
	c.mu.Unlock()
}

// SetConfigOptionRequestFnForTest overrides the SetSessionConfigOption RPC with
// the full typed request, so a test can assert the JSON type of the value (a
// boolean option must go out as true/false, not as the string "false").
// Production code must not use this.
func (c *ACPConn) SetConfigOptionRequestFnForTest(fn func(ctx context.Context, acpSessionID string, req acp.SetSessionConfigOptionRequest) error) {
	c.mu.Lock()
	c.setConfigOptionRequestFn = fn
	c.mu.Unlock()
}

// SetRawCallFnForTest overrides the raw JSON-RPC side channel (CallRaw) for
// testing. If fn is non-nil, it is called instead of the real acpRawRPC, letting
// a test assert the method name and params of a raw call (e.g. session/set_model)
// without a live agent process. Production code must not use this.
func (c *ACPConn) SetRawCallFnForTest(fn func(ctx context.Context, method string, params any) (json.RawMessage, error)) {
	c.mu.Lock()
	c.rawCallFnForTest = fn
	c.mu.Unlock()
}

// RawCallRecordForTest is one captured raw JSON-RPC call.
type RawCallRecordForTest struct {
	Method string
	Params map[string]any
}

// RawCallRecorderForTest captures raw calls made through CallRaw.
type RawCallRecorderForTest struct {
	mu    sync.Mutex
	calls []RawCallRecordForTest
}

// Calls returns a copy of the recorded calls.
func (r *RawCallRecorderForTest) Calls() []RawCallRecordForTest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RawCallRecordForTest, len(r.calls))
	copy(out, r.calls)
	return out
}

// CaptureRawCallsForTest installs a raw-RPC hook that records every call and
// succeeds. Lets a caller outside package ai assert what was sent (e.g. that a
// click-time model switch issued session/set_model). Production code must not
// use this.
func CaptureRawCallsForTest(c *ACPConn) *RawCallRecorderForTest {
	rec := &RawCallRecorderForTest{}
	c.SetRawCallFnForTest(func(_ context.Context, method string, params any) (json.RawMessage, error) {
		m, _ := params.(map[string]any)
		rec.mu.Lock()
		rec.calls = append(rec.calls, RawCallRecordForTest{Method: method, Params: m})
		rec.mu.Unlock()
		return nil, nil
	})
	return rec
}

// FailRawCallsForTest installs a raw-RPC hook that fails every call with the
// given JSON-RPC error (optionally with a data.details payload). Production
// code must not use this.
func FailRawCallsForTest(c *ACPConn, code int, message string) {
	c.SetRawCallFnForTest(func(context.Context, string, any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: code, Message: message}
	})
}

// FailRawCallsWithDetailForTest is FailRawCallsForTest with a JSON-RPC data
// payload, for asserting that an agent's own explanation reaches the response.
// Production code must not use this.
func FailRawCallsWithDetailForTest(c *ACPConn, code int, message, data string) {
	c.SetRawCallFnForTest(func(context.Context, string, any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: code, Message: message, Data: json.RawMessage(data)}
	})
}

// RegisterModelSwitchMethodForTest overrides the model-switch method lookup so a
// test can make an arbitrary backend id honor a given method. Restores the
// previous lookup on cleanup. Production code must not use this.
func RegisterModelSwitchMethodForTest(t interface{ Cleanup(func()) }, backendID, method string) {
	prev := LookupACPModelSwitchMethodFn
	LookupACPModelSwitchMethodFn = func(id string) string {
		if id == backendID {
			return method
		}
		if prev != nil {
			return prev(id)
		}
		return ""
	}
	t.Cleanup(func() { LookupACPModelSwitchMethodFn = prev })
}

// SetRecoveryRPCsFnForTest overrides the session/resume and session/load RPCs so
// the crash-recovery fallback (recoverExistingSession) can be unit-tested without
// a live agent process. Either fn may be nil to fall through to the real call.
// Production code must not use this.
func (c *ACPConn) SetRecoveryRPCsFnForTest(
	resume func(ctx context.Context, acpSID, cwd string) (*acp.ResumeSessionResponse, error),
	load func(ctx context.Context, acpSID, cwd string) (*acp.LoadSessionResponse, error),
) {
	c.mu.Lock()
	c.resumeSessionFnForTest = resume
	c.loadSessionFnForTest = load
	c.mu.Unlock()
}

// SetWireConfigIDsForTest injects the connection's agent-advertised wire
// config-option ids (category → wire id) for testing, as if an extraction had
// populated them. Production code must not use this.
func (c *ACPConn) SetWireConfigIDsForTest(ids map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wireConfigIDs == nil {
		c.wireConfigIDs = make(map[string]string, len(ids))
	}
	for category, id := range ids {
		c.wireConfigIDs[category] = id
	}
}

// InjectAliveConnForTest creates and registers an alive ACPConn for testing.
// The connection is marked as alive with a session mapping and optional client,
// so that GetOrCreateConnForLoad will find and reuse it (ensureAliveWithSession
// returns early when alive + acpSID is set). Returns the conn and a cleanup function.
// Production code must not use this.
func (m *ACPConnManager) InjectAliveConnForTest(clawbenchSID string, agent *model.Agent, acpSID string, client *ClawBenchACPClient) *ACPConn {
	conn := newACPConn(agent, clawbenchSID)
	conn.SetAliveForTest()
	conn.SetSessionMappingForTest(clawbenchSID, acpSID)
	if client != nil {
		conn.SetClientForTest(client)
	}
	m.SetConnForTest(clawbenchSID, conn)
	return conn
}

// NewACPConnForTest creates a new (uninitialized) ACPConn for testing.
// Production code must not use this.
func NewACPConnForTest(agent *model.Agent, clawbenchSID string) *ACPConn {
	return newACPConn(agent, clawbenchSID)
}

// NoteTurnRequestIDForTest records a requestId as observed during the current
// turn, exactly as the meta accumulator does in production. Production code
// must not use this.
func (c *ACPConn) NoteTurnRequestIDForTest(rid string) {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.turnRequestIDs == nil {
		c.turnRequestIDs = make(map[string]struct{})
	}
	c.turnRequestIDs[rid] = struct{}{}
}

// ResetTurnRequestIDsForTest starts a fresh turn's observed-id set, as the
// prompt path does. Production code must not use this.
func (c *ACPConn) ResetTurnRequestIDsForTest() {
	c.resetTurnRequestIDs()
}

// SetLastCompletedRequestIDsForTest seeds the completed-turn baseline that the
// replay filter compares against. Production code must not use this.
func (c *ACPConn) SetLastCompletedRequestIDsForTest(ids []string) {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	c.lastCompletedRequestIDs = make(map[string]struct{}, len(ids))
	for _, id := range ids {
		c.lastCompletedRequestIDs[id] = struct{}{}
	}
}

// LastUsedForTest reports the connection's lastUsed stamp.
//
// The only observable effect of MarkIdle is refreshing this field, so a test
// that asserts "the connection was marked idle" needs a way to read it.
// Production code must not use this.
func (c *ACPConn) LastUsedForTest() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastUsed
}

// SetLastUsedForTest overwrites the connection's lastUsed stamp so a test can
// establish a stale starting point. Production code must not use this.
func (c *ACPConn) SetLastUsedForTest(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastUsed = t
}
