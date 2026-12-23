package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// ---------------------------------------------------------------------------
// ACPConn lifecycle — spawn, ensure alive, resume, session creation
// ---------------------------------------------------------------------------

// advertiseTerminalCapability returns whether ClawBench should advertise the
// Terminal=true client capability for the given agent in ACP Initialize.
//
// Background: CodeBuddy's run_in_background Bash tool relies on the agent's
// OWN background-task registry (TaskOutput/TaskStop/TaskList). When ClawBench
// advertises Terminal=true, CodeBuddy delegates background commands to the
// host via terminal/* RPCs — but then CodeBuddy's TaskOutput tool can't find
// the host-created "term-N" task, producing "Background task not found" on
// every query. Hiding the Terminal capability makes CodeBuddy run background
// commands internally, keeping its task registry consistent.
//
// Other agents (Claude, OpenCode, etc.) either have their own task management
// decoupled from the host terminals or no background-task feature, so the
// capability is kept enabled for them.
//
// Tests can override via SetAdvertiseTerminalForTest (the override takes
// precedence over the per-agent default).

var (
	advertiseTerminal         = true
	advertiseTerminalOverride *bool
)

// advertiseTerminalCapability returns the current Terminal capability value.
func advertiseTerminalCapability(agent *model.Agent) bool {
	if advertiseTerminalOverride != nil {
		return *advertiseTerminalOverride
	}
	if spec := specForAgent(agent); spec != nil && spec.HideTerminalCapability {
		// CodeBuddy's background-task registry (TaskOutput/TaskStop) is not
		// compatible with host-managed terminals: its tools query an internal
		// registry that never sees host-created "term-N" tasks, so every
		// TaskOutput fails with "Background task not found". Hide the
		// capability so CodeBuddy manages background commands internally.
		return false
	}
	return advertiseTerminal
}

// SetAdvertiseTerminalForTest overrides the Terminal capability for tests.
// Production code must not use this.
func SetAdvertiseTerminalForTest(enabled bool) {
	advertiseTerminalOverride = &enabled
}

// ResetAdvertiseTerminalForTest clears the test override.
// Production code must not use this.
func ResetAdvertiseTerminalForTest() {
	advertiseTerminalOverride = nil
}

// advertiseReadTextFileCapability returns whether ClawBench should advertise
// the fs.readTextFile client capability for the given agent in ACP Initialize.
//
// Background: when fs.readTextFile is advertised, CodeBuddy's ToolManager
// REPLACES its native Read tool with a text-only proxy. In
// `tryAcpIntercept` (dist-server/codebuddy.js):
//
//	case L3.READ: if (acpInterceptor.isSupportRead()) return acpInterceptor.callRead(...)
//
// and `isSupportRead()` is exactly `clientCapabilities.fs.readTextFile`. The
// proxy calls the client's fs/read_text_file and line-numbers the returned
// string. Since ACP's ReadTextFileResponse carries just `{content: string}`,
// an image read through the proxy reaches the model as mojibake text (the PNG
// signature shows up as U+FFFD + "PNG"), not as an image — even though
// CodeBuddy's native ReadTool has an isImageFile → readImageFile branch that
// converts the file into an image_url payload, which
// AcpUtils.convertToolResultValueToAcp then turns into an ACP image block.
// (That branch is not the only image producer in the bundle — attachment
// references go through createImageContent — but it is the only one reachable
// from a Read tool call, which is what this capability gates.)
//
// Hiding the capability makes CodeBuddy fall back to its native ReadTool.
// Note this reroutes EVERY CodeBuddy Read, not just images, so the native
// tool's constraints now apply to text reads too: binary files are rejected
// outright ("Cannot display content of binary file"), whole-file reads are
// capped at 256KB / 20k output tokens, and reads go through CodeBuddy's own
// permission pipeline. The proxied read had none of those limits. These are
// accepted as the cost of correct image handling — and they match what plain
// `codebuddy` CLI (no ACP client, no capability) already did.
//
// fs.writeTextFile is deliberately left advertised: Write/Edit/MultiEdit are
// gated on it, and their callEdit path calls the client's readTextFile directly
// (not through isSupportRead), so edits still round-trip through ClawBench's
// fs handlers. Note the read-side guard that is given up (isPathAllowed) was
// already near-vacuous in production: RootPaths is ["/"] on Unix, so it only
// enforced "the path is absolute".
//
// Other agents (Claude, Codex, ...) do not swap their Read tool this way, so
// the capability stays advertised for them.
//
// Tests can override via SetAdvertiseReadTextFileForTest (the override takes
// precedence over the per-agent default).

var advertiseReadTextFileOverride *bool

// advertiseReadTextFileCapability returns the current fs.readTextFile value.
func advertiseReadTextFileCapability(agent *model.Agent) bool {
	if advertiseReadTextFileOverride != nil {
		return *advertiseReadTextFileOverride
	}
	if spec := specForAgent(agent); spec != nil && spec.HideReadTextFileCapability {
		return false
	}
	return true
}

// SetAdvertiseReadTextFileForTest overrides the fs.readTextFile capability for
// tests. Production code must not use this.
func SetAdvertiseReadTextFileForTest(enabled bool) {
	advertiseReadTextFileOverride = &enabled
}

// ResetAdvertiseReadTextFileForTest clears the test override.
// Production code must not use this.
func ResetAdvertiseReadTextFileForTest() {
	advertiseReadTextFileOverride = nil
}

// fileSystemCapabilities builds the fs client capability pair advertised in
// Initialize. fs.readTextFile is gated per-agent (see
// advertiseReadTextFileCapability) while fs.writeTextFile stays advertised:
// CodeBuddy's Write/Edit/MultiEdit are gated on it, and their callEdit path
// reads through the client directly rather than via isSupportRead, so writes
// keep flowing through ClawBench's fs handlers even after the read capability
// is hidden.
func fileSystemCapabilities(agent *model.Agent) acp.FileSystemCapabilities {
	return acp.FileSystemCapabilities{
		ReadTextFile:  advertiseReadTextFileCapability(agent),
		WriteTextFile: true,
	}
}

// buildInitializeRequest assembles the Initialize request ClawBench sends when
// spawning an agent. Extracted from spawnLocked so the advertised client
// capabilities can be asserted in a unit test: the per-agent capability
// decisions only take effect if they actually reach this request, and without
// this seam the wiring has no non-integration coverage (integration tests are
// build-tagged and never run in CI).
func buildInitializeRequest(agent *model.Agent, detachBackground bool) acp.InitializeRequest {
	capabilities := `{"air":{"version":1,"capabilities":["asyncTasks"]}}`
	if detachBackground {
		capabilities = `{"air":{"version":1,"capabilities":["asyncTasks","backgroundSubagents"]}}`
	}
	meta := acp.Meta{"jetbrains": json.RawMessage(capabilities)}
	if agent != nil {
		if behavior := acpBehavior(agent.Backend); behavior != nil && behavior.ClientCapabilitiesMeta != nil {
			for key, value := range behavior.ClientCapabilitiesMeta(agent) {
				meta[key] = value
			}
		}
	}
	return acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Meta:     meta,
			Fs:       fileSystemCapabilities(agent),
			Terminal: advertiseTerminalCapability(agent),
			// OpenCode asks questions through `elicitation/create` (form mode)
			// and, without this flag, never sends the form at all: it answers the
			// model with "the question couldn't be shown to the user in this
			// client" and the user loses the choice (#633). The handler lives in
			// acp_elicitation.go; advertising without it would be worse than not
			// advertising, because the agent would then send a request nobody
			// answers.
			Elicitation: &acp.ElicitationCapabilities{
				Form: &acp.ElicitationFormCapabilities{},
			},
			// schema 1.32's plan operations: plan_update / plan_removed.
			// The panel now handles both; without this an agent keeps sending
			// the legacy `plan` shape (one plan per session, no plan IDs).
			Plan: &acp.PlanCapabilities{},
			// Boolean config options are only sent to clients that advertise
			// them. The card renders them as On/Off and the set path uses the
			// boolean session/set_config_option variant.
			Session: &acp.ClientSessionCapabilities{
				ConfigOptions: &acp.SessionConfigOptionsCapabilities{
					Boolean: &acp.BooleanConfigOptionCapabilities{},
				},
			},
		},
		ClientInfo: &acp.Implementation{
			Name:    "clawbench",
			Version: "1.0.0",
		},
	}
}

// EnsureAlive ensures the connection has a live agent process and initialized
// ACP connection, but does NOT create/resume a session. Used by ListSessions
// which needs an alive connection but no session.
func (c *ACPConn) EnsureAlive(ctx context.Context, cwd string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.alive && c.isAliveLocked() {
		c.lastUsed = time.Now()
		return nil
	}

	return c.spawnLocked(ctx)
}

// ListSessions calls the ACP ListSessions RPC on this connection's client.
func (c *ACPConn) ListSessions(ctx context.Context, cursor *string) ([]acp.SessionInfo, *string, error) {
	c.mu.Lock()
	if !c.alive || c.conn == nil {
		c.mu.Unlock()
		return nil, nil, fmt.Errorf("acp: connection not alive for ListSessions")
	}
	conn := c.conn
	fn := c.listSessionsFn
	c.mu.Unlock()

	// Use test override if set
	if fn != nil {
		return fn(ctx, cursor)
	}

	req := acp.ListSessionsRequest{}
	if cursor != nil {
		req.Cursor = cursor
	}
	resp, err := conn.ListSessions(ctx, req)
	if err != nil {
		return nil, nil, fmt.Errorf("acp: ListSessions: %w", err)
	}
	return resp.Sessions, resp.NextCursor, nil
}

// ensureAliveWithSession ensures the connection is alive and has a valid ACP session.
// If the process is dead, it respawns and tries ResumeSession recovery, falling back to NewSession.
// Returns isNew=true if a new ACP session was created, false if reusing or recovered.
func (c *ACPConn) ensureAliveWithSession(ctx context.Context, cwd string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.lockCwdLocked(cwd)

	want, reusable := c.configDriftLocked()
	if reusable {
		slog.Debug("acp conn: reusing existing connection", "clawbench_sid", c.clawbenchSID, "acp_sid", c.acpSID)
		c.lastUsed = time.Now()
		return false, nil
	}

	// Snapshot cached config state before spawn
	prevConfig := c.snapshotCachedConfig()

	// From here on the session is being (re)established: spawn → new / resume /
	// load → re-apply the user's config. While this is in effect, an agent
	// announcement about mode/config is its OWN persisted default (CodeBuddy
	// announces "default" ~200ms before the resume response), not a user
	// action, so notification handlers ignore it entirely. The truthful state
	// is emitted once by EmitSessionStateEvents right after this returns.
	c.SetEstablishingSession(true)
	defer c.SetEstablishingSession(false)

	// Save acpSID before spawnLocked clears it
	preSpawnAcpSID := c.acpSID

	// Need to spawn or respawn
	spawnStart := time.Now()
	if err := c.spawnLocked(ctx); err != nil {
		return false, err
	}
	slog.Info("acp perf: ensureAliveWithSession.spawnLocked", "clawbench_sid", c.clawbenchSID, "elapsed", time.Since(spawnStart))

	// LoadSession branch — explicit load request (acp-load endpoint).
	// drainReplay=false: the caller (ServeACPLoadSession) reads the buffered
	// SessionUpdate notifications to replay the conversation into the DB, so the
	// buffer must be preserved.
	if c.loadTargetSID != "" {
		loadSID := c.loadTargetSID
		c.loadTargetSID = "" // clear to prevent reuse on next call
		return c.recoverViaLoadSession(ctx, cwd, loadSID, false)
	}

	// Recover a previous session after the process died, or create one when
	// there is nothing to recover.
	acpSID := c.recoverableSessionIDLocked(preSpawnAcpSID)
	if acpSID == "" {
		return c.createSessionLocked(ctx, cwd, want)
	}
	if err := c.recoverExistingSession(ctx, cwd, acpSID, prevConfig); err != nil {
		return false, err
	}
	// The session now carries the servers this version describes. Recording
	// it here (and not before the call) keeps a failed recovery from
	// claiming the new policy was applied.
	c.mcpVersion = want.mcp
	c.providerVersion = want.provider
	return false, nil
}

// lockCwdLocked pins the connection's working directory on first use — used by
// spawnLocked to set cmd.Dir so the ACP process starts in the correct project
// directory instead of inheriting the ClawBench server's cwd — and warns when a
// later caller asks for a different one.
//
// Caller holds c.mu.
func (c *ACPConn) lockCwdLocked(cwd string) {
	if c.cwd == "" && cwd != "" {
		c.cwd = cwd
		slog.Info("acp conn: cwd locked on first call",
			slog.String("clawbench_sid", c.clawbenchSID),
			slog.String("cwd", cwd))
	}
	if c.cwd != cwd && cwd != "" {
		slog.Warn("acp conn: cwd mismatch — cwd is already locked, ignoring new value",
			slog.String("clawbench_sid", c.clawbenchSID),
			slog.String("locked_cwd", c.cwd),
			slog.String("requested_cwd", cwd))
	}
}

// connConfigVersions are the config fingerprints a live session was built with.
type connConfigVersions struct {
	mcp      string
	provider string
}

// configDriftLocked reports the config versions this turn wants and whether the
// live session can serve it as-is.
//
// MCP servers are bound at session creation (new / load / resume), so a config
// or per-agent policy edit cannot reach a live session. Comparing the hash HERE
// (between turns, c.mu held) lets the change take effect on the next turn
// without interrupting a running one. Killing connections on PATCH instead
// would abort whatever the user is watching.
//
// The version covers the policy only, NOT the agent's advertised capabilities —
// see model.Config.MCPPolicyVersion for why hashing the filtered list would
// force a reconnect on every fresh process.
//
// Provider environment is fixed when the process is spawned. Its fingerprint is
// compared here for the same reason: an edit takes effect on the next turn
// instead of requiring the user to kill the session.
//
// Caller holds c.mu.
func (c *ACPConn) configDriftLocked() (connConfigVersions, bool) {
	want := connConfigVersions{
		mcp:      c.mcpPolicyVersion(),
		provider: model.ProviderEnvVersion(c.agent.ID),
	}
	mcpChanged := want.mcp != c.mcpVersion
	providerChanged := want.provider != c.providerVersion
	c.logMCPReconnectLocked(mcpChanged, want.mcp)
	if providerChanged && c.alive {
		slog.Info("acp conn: model provider changed, reconnecting before this turn",
			"clawbench_sid", c.clawbenchSID,
			"old_version", c.providerVersion,
			"new_version", want.provider)
	}
	return want, c.canReuseLocked() && !mcpChanged && !providerChanged
}

// recoverableSessionIDLocked returns the ACP session id to re-attach after a
// respawn: the in-memory one saved before spawnLocked cleared it, or the
// persisted external_session_id when memory lost it.
//
// The DB fallback handles cases where the in-memory acpSID was lost — e.g.,
// after ResumeSession failure called killProcessLocked (which clears acpSID), or
// after idle sweep called close() (which also clears acpSID and removes from
// pool, but the new conn's GetOrCreateConn may not pre-populate if the DB write
// was delayed).
//
// Caller holds c.mu.
func (c *ACPConn) recoverableSessionIDLocked(preSpawnAcpSID string) string {
	if preSpawnAcpSID != "" {
		return preSpawnAcpSID
	}
	extID := getExternalSessionID(c.clawbenchSID)
	if extID == "" {
		return ""
	}
	slog.Info("acp conn: recovered acpSID from DB (in-memory was empty)",
		"clawbench_sid", c.clawbenchSID, "acp_sid", extID)
	return extID
}

// createSessionLocked opens a brand-new ACP session on the live connection.
//
// MCP servers are injected on ALL FOUR session-establishing paths
// (new / load / resume / SyncLoadSession). Missing one produces the "works
// until the process restarts, then the tools vanish" failure.
//
// Caller holds c.mu.
func (c *ACPConn) createSessionLocked(ctx context.Context, cwd string, want connConfigVersions) (bool, error) {
	mcpServers := c.mcpServersForSession()

	newSessCtx, newSessCancel := context.WithTimeout(ctx, newSessionTimeout(len(mcpServers)))
	defer newSessCancel()

	newSessStart := time.Now()
	slog.Info("acp conn: calling NewSession with cwd",
		slog.String("clawbench_sid", c.clawbenchSID),
		slog.String("cwd", cwd),
		slog.String("c.cwd", c.cwd),
		"mcp_servers", len(mcpServers),
		"timeout", newSessionTimeout(len(mcpServers)))
	sessResp, err := c.conn.NewSession(newSessCtx, acp.NewSessionRequest{
		Cwd:        cwd,
		McpServers: mcpServers,
	})
	slog.Info("acp perf: ensureAliveWithSession.NewSession", "clawbench_sid", c.clawbenchSID, "elapsed", time.Since(newSessStart), "error", err)
	if err != nil {
		c.alive = false
		c.aliveNow.Store(false)
		return false, fmt.Errorf("acp: session/new: %w", err)
	}

	c.acpSID = string(sessResp.SessionId)
	c.lastNewSessionResp = &sessResp
	c.lastUsed = time.Now()
	c.mcpVersion = want.mcp
	c.providerVersion = want.provider
	slog.Info("acp conn: created new session", "clawbench_sid", c.clawbenchSID, "acp_sid", c.acpSID)
	// Some agents start every session in a state this host cannot accept (kiro
	// advertises autopilot=on, which skips the permission flow entirely). The
	// value can only be written after session/new and resets with each new
	// session, so the backend's declared defaults are applied here.
	c.applyInitialConfigOptionsLocked(ctx, sessResp.ConfigOptions)

	// Learn whether session/fork actually works. It runs HERE, not after
	// Initialize, because the probe forks a REAL session: a made-up id cannot
	// tell an implementation from a registered stub (kimi 1.46.0 answers
	// -32603 NotImplementedError for both). A brand-new session is the cheapest
	// real one, and the probe deletes the fork it creates.
	if c.agent != nil && c.agent.ID != "" {
		refreshForkSessionCapability(ctx, c, c.agent.ID, c.acpSID)
	}
	return true, nil
}

// isMethodNotFound reports whether err is a JSON-RPC -32601 Method not found
// response, i.e. the agent does not implement the requested RPC.
func isMethodNotFound(err error) bool {
	var reqErr *acp.RequestError
	return errors.As(err, &reqErr) && reqErr.Code == -32601
}

// canReuseLocked reports whether the live process can serve the next turn as-is.
// Caller holds c.mu.
func (c *ACPConn) canReuseLocked() bool {
	return c.alive && c.isAliveLocked() && c.acpSID != ""
}

// logMCPReconnectLocked records why a live connection is being replaced.
func (c *ACPConn) logMCPReconnectLocked(mcpChanged bool, wantVersion string) {
	if !c.alive || !mcpChanged {
		return
	}
	slog.Info("acp conn: MCP policy changed, reconnecting before this turn",
		"clawbench_sid", c.clawbenchSID,
		"old_version", c.mcpVersion,
		"new_version", wantVersion)
}

// newSessionTimeout is the deadline for session/new.
//
// It depends on whether MCP servers are attached: starting them is synchronous
// in session/new, and a server that accepts the connection but never answers (a
// script with a bug that blocks on stdin) costs the agent's own MCP timeout
// before the call returns. Measured 2026-10-19 across the probed backends:
// 30-80s for that shape, against 0.1-3s normally — so 30s turned a slow start
// into a failed session.
func newSessionTimeout(mcpServers int) time.Duration {
	if mcpServers > 0 {
		return 120 * time.Second
	}
	return 30 * time.Second
}

// Deadlines for session/load, split by whether the backend can resume across
// processes at all.
const (
	// loadSessionTimeoutDefault applies when session/resume works across
	// processes. load is then only the -32601 fallback (the agent does not
	// implement resume at all), so it either replays a conversation that a
	// normal resume would have handled instantly, or is not used; 60s covers
	// that replay.
	loadSessionTimeoutDefault = 60 * time.Second

	// loadSessionTimeoutProcessLocalResume applies when
	// BackendSpec.ACPResumeIsProcessLocal is set (e.g. openclaw's bridge).
	// There, load is the ONLY recovery path: the agent cannot resume an id from
	// a previous process, so EVERY bridge restart replays the whole
	// conversation. The replay cost scales with history length, not with a
	// fixed startup cost, so a session with thousands of messages does not fit
	// in 60s — and timing out used to mark the session unrecoverable, i.e. the
	// user lost it for good.
	//
	// A flat value rather than one scaled by history size because this path
	// only holds session ids, not a message count; 5 minutes is a bounded upper
	// estimate for the replay.
	loadSessionTimeoutProcessLocalResume = 300 * time.Second
)

// resumeSessionTimeout is the deadline for session/resume, which only
// re-attaches to existing session state and does not replay history — its cost
// is a startup handshake, not a function of conversation length.
const resumeSessionTimeout = 30 * time.Second

// loadSessionTimeout returns the deadline for session/load on this connection.
// See the constants above for why it depends on the backend.
func (c *ACPConn) loadSessionTimeout() time.Duration {
	if spec := c.backendSpec(); spec != nil && spec.ACPResumeIsProcessLocal {
		return loadSessionTimeoutProcessLocalResume
	}
	return loadSessionTimeoutDefault
}

// errSessionRecoveryTimeout marks a recovery RPC that ran out of time instead
// of being refused.
//
// The distinction is the difference between "we stopped waiting" and "the
// conversation is gone": a refusal (-32601, -32002, any business error) means
// the agent no longer has the session, while a timeout only means the replay
// did not finish. In the timeout case the session mapping is preserved
// (killAndMarkDeadLocked keeps acpSID), so the next turn retries the same
// recovery — reporting it as "unrecoverable" tells the user their history is
// lost when it is not.
//
// It deliberately does NOT wrap context.DeadlineExceeded: the transport layer
// classifies a deadline as a peer disconnect (isACPPeerDisconnected) and
// silently re-runs the entire recovery once, which for a load that replays the
// whole conversation would double an already multi-minute wait. The underlying
// cause is logged by recoveryFailure.
var errSessionRecoveryTimeout = errors.New("session recovery timed out")

// isRecoveryTimeout reports whether a failed recovery RPC ran out of time
// rather than being refused.
func isRecoveryTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// The ACP SDK converts a context deadline into a -32603 RequestError that
	// carries the original text in its data, so errors.Is no longer sees it.
	return isACPDeadlineMsg(err.Error())
}

// errSessionGone marks a failed recovery whose cause is "the agent does not have
// this session any more" (see isSessionGoneError).
//
// It is a sentinel rather than a re-classification at the caller because only a
// RECOVERY RPC can prove the session is gone. The same JSON-RPC codes can come
// back from session/new or Initialize for an unrelated missing resource, and
// acting on those would drop a session that still exists.
var errSessionGone = errors.New("the agent no longer has this session")

// recoveryFailure reports a failed session-recovery RPC and turns it into the
// error the caller returns.
//
// Caller holds c.mu (ensureAliveWithSession). The process is killed either way
// — after a failed load/resume it cannot be trusted to serve the next turn —
// but a timeout is reported as retryable and a refusal as unrecoverable (see
// errSessionRecoveryTimeout).
//
// A refusal that says the session does not exist (isSessionGoneError) also
// DROPS the mapping, in memory and in the DB. Unlike a timeout there is nothing
// left to retry, and keeping the id is actively harmful: every later turn (and
// every server restart, which re-reads external_session_id) would re-attempt the
// same dead id and fail the same way — the group member of issue #669 that could
// never speak again. Dropping it lets the caller start a fresh session, and lets
// captureExternalSessionID persist the replacement id.
func (c *ACPConn) recoveryFailure(rpc, acpSID string, timeout time.Duration, cause error) error {
	c.killAndMarkDeadLocked()
	if isRecoveryTimeout(cause) {
		slog.Warn("acp conn: session recovery timed out, session mapping preserved for a retry",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "rpc", rpc,
			"timeout", timeout, "error", cause)
		return fmt.Errorf("acp: session %s %s timed out after %s (retryable, session preserved): %w",
			acpSID, rpc, timeout, errSessionRecoveryTimeout)
	}
	slog.Error("acp conn: session recovery failed, session is unrecoverable",
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "rpc", rpc, "error", cause)
	if isSessionGoneError(cause) {
		// Compare-and-clear: killAndMarkDeadLocked released c.mu while reaping
		// the process, so another caller (the acp-load endpoint, EnsureAlive)
		// may have established a session in that window. Wiping its id would
		// destroy a session that is alive.
		//
		// c.acpSID is normally EMPTY here (spawnLocked cleared it before the
		// recovery RPC), so the empty case is the ordinary path, not a guard
		// that never fires.
		//
		// The DB write below runs with c.mu held, so the lock order is
		// c.mu → store write lock — the same order recoverableSessionIDLocked
		// already uses for its read, and no service path takes them in reverse.
		// It must happen HERE, before the caller's NewSessionFallback, because
		// that rebuild re-reads this column.
		if c.acpSID == "" || c.acpSID == acpSID {
			c.acpSID = ""
			clearExternalSessionID(c.clawbenchSID)
			slog.Warn("acp conn: agent no longer has this session, dropped the stale mapping so the next attempt starts fresh",
				"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "rpc", rpc)
		}
		// Two %w verbs: the caller must be able to see BOTH the sentinel (to
		// decide on a fresh session) and the original business error (which
		// names the code and the agent's own wording).
		return fmt.Errorf("acp: session %s %s failed: %w: %w", acpSID, rpc, errSessionGone, cause)
	}
	return fmt.Errorf("acp: session %s %s failed: %w", acpSID, rpc, cause)
}

// recoverExistingSession re-attaches to a prior session after the agent process
// died. On success ensureAliveWithSession reports isNew=false, so this helper
// only needs to signal failure.
//
// It tries ResumeSession first, which only re-attaches to the existing session
// state without replaying history. LoadSession replays the entire conversation,
// which is very slow for long conversations — see loadSessionTimeout for the
// per-backend deadlines and why a process-local-resume backend gets a longer
// one.
//
// ResumeSession is NOT universally implemented. It is a non-standard RPC, and
// SessionCapabilities.Resume is an unreliable signal: CodeBuddy implements
// session/resume without advertising it, while pi-acp neither advertises nor
// implements it. Gating on the capability therefore broke CodeBuddy (it was
// wrongly routed to LoadSession). We instead attempt ResumeSession and fall back
// to the standard session/load only on a -32601 Method not found response — the
// authoritative runtime signal.
//
// On failure this helper does NOT start a new session itself (amnesia): it
// returns the error so the caller decides. Every failure goes through
// recoveryFailure, which kills the process and distinguishes three outcomes:
//   - a timeout keeps acpSID (killAndMarkDeadLocked, not killProcessLocked) so a
//     later prompt can retry, and is reported as retryable;
//   - "the agent does not have this session" (isSessionGoneError) drops acpSID
//     AND the persisted id, so the caller may continue on a fresh session;
//   - any other refusal is reported as unrecoverable and keeps the mapping.
func (c *ACPConn) recoverExistingSession(ctx context.Context, cwd, acpSID string, prevConfig cachedConfigSnapshot) error {
	// opencode's session can be moved into another directory (a git worktree)
	// from inside the conversation, while ACP still expects every resume to
	// carry the session's own directory. Ask it where the session actually
	// lives before re-attaching; see reportedRecoveryCwd.
	cwd = c.reportedRecoveryCwd(ctx, cwd, acpSID)

	// An agent whose session/resume is process-local answers a cross-process
	// resume with a BUSINESS error, not -32601, so the fallback below would
	// never fire and every restart would strand the conversation. Go straight to
	// session/load for those (BackendSpec.ACPResumeIsProcessLocal; measured on
	// openclaw's bridge).
	//
	// spec == nil means the backend is not in the registry, which has TWO very
	// different causes and only one of them is a problem:
	//   - it genuinely has no spec (a user-defined ACP agent, model.CustomACPBackend
	//     is deliberately not registered — its command is user-supplied); or
	//   - the registry had not been populated yet when this ran, so a real spec's
	//     capabilities (including ACPResumeIsProcessLocal) are invisible and
	//     recovery silently takes the resume-first path.
	// Production imports the backend subpackages, so their init() runs before any
	// connection exists; the second cause is a test/early-startup shape. It is
	// logged rather than treated as an error because the fallback is still a
	// correct (just slower, and possibly -32603-doomed) path — but without this
	// line the two cases are indistinguishable in the logs.
	spec := c.backendSpec()
	if spec == nil {
		backend := ""
		if c.agent != nil {
			backend = c.agent.Backend
		}
		slog.Warn("acp conn: backend has no registered spec, recovery cannot read its capability flags",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "backend", backend,
			"note", "expected for a custom-acp agent; otherwise the backend registry was not populated yet")
	}
	if spec != nil && spec.ACPResumeIsProcessLocal {
		slog.Info("acp conn: backend's session/resume is process-local, recovering via LoadSession",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "backend", c.agent.Backend)
		if _, loadErr := c.recoverViaLoadSession(ctx, cwd, acpSID, true); loadErr != nil {
			return c.recoveryFailure("LoadSession", acpSID, c.loadSessionTimeout(), loadErr)
		}
		c.reapplyConfigAfterResume(ctx, acpSID, prevConfig)
		return nil
	}

	slog.Info("acp conn: recovering previous session via ResumeSession",
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
	err := c.recoverViaResumeSession(ctx, cwd, acpSID, prevConfig)
	if err == nil {
		return nil
	}

	if isMethodNotFound(err) {
		// The agent does not implement session/resume — recover via the standard
		// session/load instead. recoverViaResumeSession set alive=false on
		// failure; restore it because the process is still usable. This runs with
		// c.mu already held (see ensureAliveWithSession), so assign directly —
		// taking the lock here would self-deadlock.
		c.alive = true
		c.aliveNow.Store(true)
		slog.Info("acp conn: agent does not implement session/resume, recovering via LoadSession",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "backend", c.agent.Backend)
		if _, loadErr := c.recoverViaLoadSession(ctx, cwd, acpSID, true); loadErr != nil {
			return c.recoveryFailure("LoadSession", acpSID, c.loadSessionTimeout(), loadErr)
		}
		c.reapplyConfigAfterResume(ctx, acpSID, prevConfig)
		return nil
	}

	return c.recoveryFailure("ResumeSession", acpSID, resumeSessionTimeout, err)
}

// recoveryCwdPageLimit bounds how many session/list pages recovery scans
// for the target session id. Agents return ~100 sessions per page in
// most-recently-updated order, so the session being recovered is normally on
// the first page; the cap only keeps a missing id from delaying recovery
// indefinitely.
const recoveryCwdPageLimit = 20

// reportedRecoveryCwd returns the working directory the agent itself reports for
// acpSID, falling back to requested when it cannot be determined.
//
// ACP requires every resume/load to carry the session's working directory, and
// some agents validate that value against the directory stored on the session
// (opencode: packages/cli/src/acp/service.ts, getSession →
// SessionDirectoryMismatchError, "does not belong to cwd"). They do not
// otherwise use the value: the session is re-attached at its own stored
// directory.
//
// The problem is an agent that can move a session between directories from
// inside the conversation (opencode's session_move tool, typically into a git
// worktree): the ACP layer neither notifies the client nor exposes a
// single-session lookup. ClawBench always resumes a project at its root, so
// after such a move the next server restart sends the old directory and the
// conversation becomes unrecoverable. session/list is the one ACP method that
// exposes the stored directory (there is no session/get), so recovery asks for
// it before re-attaching.
//
// Only backends that declare ACPRecoversByReportedCwd get this treatment: the
// others do not relocate an existing session on their own, so the extra RPC and
// behavior change would buy nothing there. Any failure is non-fatal — recovery
// proceeds with the requested cwd exactly as before.
func (c *ACPConn) reportedRecoveryCwd(ctx context.Context, requested, acpSID string) string {
	if acpSID == "" || c.agent == nil {
		return requested
	}
	if spec := c.backendSpec(); spec == nil || !spec.ACPRecoversByReportedCwd {
		return requested
	}
	if c.conn == nil && c.listSessionsFn == nil {
		return requested
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var cursor *string
	scanned := 0
	for range recoveryCwdPageLimit {
		sessions, next, err := c.listRecoverySessions(lookupCtx, cursor)
		if err != nil {
			slog.Warn("acp conn: session/list failed during recovery, resuming with the requested cwd",
				"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "error", err)
			return requested
		}
		scanned += len(sessions)
		if found, ok := c.reportedSessionCwd(sessions, requested, acpSID); ok {
			return found
		}
		if next == nil || *next == "" {
			break
		}
		cursor = next
	}
	slog.Debug("acp conn: session/list did not contain the session, resuming with the requested cwd",
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
		"requested_cwd", requested, "sessions_scanned", scanned)
	return requested
}

// listRecoverySessions fetches one page of the agent's session list, through the
// injected lister in tests or the live ACP connection otherwise.
func (c *ACPConn) listRecoverySessions(ctx context.Context, cursor *string) ([]acp.SessionInfo, *string, error) {
	if c.listSessionsFn != nil {
		return c.listSessionsFn(ctx, cursor)
	}
	resp, err := c.conn.ListSessions(ctx, acp.ListSessionsRequest{Cursor: cursor})
	if err != nil {
		return nil, nil, err
	}
	return resp.Sessions, resp.NextCursor, nil
}

// reportedSessionCwd looks for acpSID among one page of sessions. ok reports
// whether the session was found at all; the returned cwd is the one to resume
// with (requested when opencode's answer is empty, unchanged or unusable).
func (c *ACPConn) reportedSessionCwd(sessions []acp.SessionInfo, requested, acpSID string) (string, bool) {
	for _, sess := range sessions {
		if sess.SessionId != acp.SessionId(acpSID) {
			continue
		}
		found := strings.TrimSpace(sess.Cwd)
		if found == "" || filepath.Clean(found) == filepath.Clean(requested) {
			return requested, true
		}
		info, statErr := os.Stat(found)
		if statErr != nil || !info.IsDir() {
			slog.Warn("acp conn: opencode reports a session directory that is not usable, resuming with the requested cwd",
				"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
				"reported_cwd", found, "requested_cwd", requested, "error", statErr)
			return requested, true
		}
		slog.Info("acp conn: opencode reports the session lives in another directory, resuming there",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
			"reported_cwd", found, "requested_cwd", requested)
		return found, true
	}
	return "", false
}

// cachedConfigSnapshot holds previously-set config values to re-apply after respawn.
type cachedConfigSnapshot struct {
	mode   string
	model  string
	effort string
	// extras are the generic agent options this session had flipped (e.g.
	// codex's fast-mode: on). Config id → value; nil when nothing was set.
	extras map[string]string
}

// snapshotCachedConfig captures current session-level config values before a respawn.
// Takes stateMu, not c.mu: the caller (ensureAliveWithSession) already holds c.mu,
// and stateMu is a leaf lock so acquiring it there is safe.
func (c *ACPConn) snapshotCachedConfig() cachedConfigSnapshot {
	c.stateMu.Lock()
	mode, model, effort := c.currentModeID, c.currentModelID, c.currentThinkingEffortID
	var extras map[string]string
	if len(c.extraConfigOptions) > 0 && len(c.currentSelections) > 0 {
		extras = make(map[string]string, len(c.extraConfigOptions))
		for _, e := range c.extraConfigOptions {
			if v := c.currentSelections[e.ConfigID]; v != "" {
				extras[e.ConfigID] = v
			}
		}
	}
	c.stateMu.Unlock()
	return cachedConfigSnapshot{mode: mode, model: model, effort: effort, extras: extras}
}

// recoverViaLoadSession recovers a session via LoadSession and returns
// isNew=true (the session was re-established on a fresh process).
//
// Two callers:
//   - the explicit endpoints (acp-load, acp-sync), with drainReplay=false;
//   - automatic crash recovery, when the agent answered -32601 for
//     session/resume (see recoverExistingSession), with drainReplay=true.
//
// drainReplay controls whether the LoadSession replay buffer is drained:
//   - true  (automatic recovery, acp-sync): the replayed messages are already
//     persisted in ClawBench's DB, so they must be drained so they don't leak
//     into the live stream (which would double-display them).
//   - false (acp-load endpoint): the caller (ServeACPLoadSession) reads the
//     buffered SessionUpdate notifications to persist the replay into the DB,
//     so the buffer must be preserved.
func (c *ACPConn) recoverViaLoadSession(ctx context.Context, cwd, loadSID string, drainReplay bool) (bool, error) {
	timeout := c.loadSessionTimeout()
	loadCtx, loadCancel := context.WithTimeout(ctx, timeout)
	defer loadCancel()

	c.loadSessionActive.Store(true)
	if c.client != nil {
		// Clear any end marker from a previous replay so this replay's
		// completion is judged on its own marker.
		c.client.ResetReplayEnd()
	}
	loadStart := time.Now()
	var loadResp acp.LoadSessionResponse
	var err error
	if c.loadSessionFnForTest != nil {
		var resp *acp.LoadSessionResponse
		resp, err = c.loadSessionFnForTest(loadCtx, loadSID, cwd)
		if resp != nil {
			loadResp = *resp
		}
	} else {
		loadResp, err = c.conn.LoadSession(loadCtx, acp.LoadSessionRequest{
			SessionId:  acp.SessionId(loadSID),
			Cwd:        cwd,
			McpServers: c.mcpServersForSession(),
		})
	}
	slog.Info("acp perf: ensureAliveWithSession.LoadSession", "clawbench_sid", c.clawbenchSID, "acp_sid", loadSID, "timeout", timeout, "elapsed", time.Since(loadStart), "error", err)

	if err != nil {
		c.alive = false
		c.aliveNow.Store(false)
		c.loadSessionActive.Store(false)
		return false, fmt.Errorf("acp: session/load: %w", err)
	}

	c.acpSID = loadSID
	c.lastLoadSessionResp = &loadResp
	c.lastUsed = time.Now()

	// For automatic recovery (drainReplay=true): clear the active flag and drain
	// the replay buffer. The replayed messages are already persisted in
	// ClawBench's DB, so they must not be routed to the live stream. Leaving
	// loadSessionActive set would cause all subsequent SessionUpdate
	// notifications (including the new prompt's output) to be swallowed into the
	// buffer instead of reaching the stream, hanging the conversation.
	//
	// For the explicit acp-load path (drainReplay=false): keep loadSessionActive
	// set and the buffer intact. The caller (ServeACPLoadSession) waits a short
	// delay for late-arriving replay notifications to accumulate in the buffer,
	// then clears the flag itself and persists the replay to the DB.
	if drainReplay {
		if c.client != nil {
			c.client.GetAndClearLoadSessionBuf()
		}
		c.loadSessionActive.Store(false)
	}

	slog.Info("acp conn: loaded session via LoadSession", "clawbench_sid", c.clawbenchSID, "acp_sid", loadSID)
	return true, nil
}

// recoverViaResumeSession recovers a session via ResumeSession and re-applies config.
func (c *ACPConn) recoverViaResumeSession(ctx context.Context, cwd, acpSID string, prevConfig cachedConfigSnapshot) error {
	resumeCtx, resumeCancel := context.WithTimeout(ctx, resumeSessionTimeout)
	defer resumeCancel()

	resumeStart := time.Now()
	slog.Info("acp conn: calling ResumeSession with cwd",
		slog.String("clawbench_sid", c.clawbenchSID),
		slog.String("acp_sid", acpSID),
		slog.String("cwd", cwd),
		slog.String("c.cwd", c.cwd))
	var resumeResp acp.ResumeSessionResponse
	var err error
	if c.resumeSessionFnForTest != nil {
		var resp *acp.ResumeSessionResponse
		resp, err = c.resumeSessionFnForTest(resumeCtx, acpSID, cwd)
		if resp != nil {
			resumeResp = *resp
		}
	} else {
		resumeResp, err = c.conn.ResumeSession(resumeCtx, acp.ResumeSessionRequest{
			SessionId:  acp.SessionId(acpSID),
			Cwd:        cwd,
			McpServers: c.mcpServersForSession(),
		})
	}
	slog.Info("acp perf: recoverViaResumeSession.ResumeSession", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "elapsed", time.Since(resumeStart), "error", err)
	if err != nil {
		slog.Error("acp conn: ResumeSession failed",
			"clawbench_sid", c.clawbenchSID,
			"acp_sid", acpSID,
			"error", err)
		c.alive = false
		c.aliveNow.Store(false)
		return fmt.Errorf("acp: ResumeSession failed for session %s: %w", acpSID, err)
	}
	c.acpSID = acpSID
	c.lastResumeSessionResp = &resumeResp
	c.lastUsed = time.Now()
	slog.Info("acp conn: recovered session via ResumeSession", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)

	c.reapplyConfigAfterResume(ctx, acpSID, prevConfig)

	return nil
}

// reapplyConfigAfterResume re-applies cached mode/model/thinking config after a ResumeSession.
// Config ids are resolved to what the agent advertised (resolveWireConfigIDLocked —
// c.mu is held on this path via ensureAliveWithSession), falling back to the
// historical hardcoded ids.
func (c *ACPConn) reapplyConfigAfterResume(ctx context.Context, acpSID string, prevConfig cachedConfigSnapshot) {
	reapplyStart := time.Now()
	c.reapplyConfigOption(ctx, acpSID, c.resolveWireConfigIDLocked("mode", "mode"), prevConfig.mode)
	c.reapplyModelSelection(ctx, acpSID, prevConfig.model)
	c.reapplyConfigOption(ctx, acpSID, c.resolveWireConfigIDLocked("thought_level", "thinkingEffort"), prevConfig.effort)
	// Generic agent options (e.g. codex's fast-mode) are re-applied by their own
	// wire id. Sorted so the RPC order is deterministic for tests and logs.
	extraIDs := make([]string, 0, len(prevConfig.extras))
	for id := range prevConfig.extras {
		extraIDs = append(extraIDs, id)
	}
	sort.Strings(extraIDs)
	for _, id := range extraIDs {
		c.reapplyConfigOption(ctx, acpSID, id, prevConfig.extras[id])
	}
	slog.Info("acp perf: reapplyConfigAfterResume.total", "clawbench_sid", c.clawbenchSID, "elapsed", time.Since(reapplyStart),
		"mode", prevConfig.mode, "model", prevConfig.model, "effort", prevConfig.effort, "extras", len(extraIDs))
}

// reapplyConfigOption sets a config option on the resumed session if the value is non-empty
// and the connection is still alive. Called with c.mu held; temporarily unlocks for the RPC.
//
// This unlock→RPC→re-lock pattern is the ONLY safe way to make an RPC while holding c.mu.
// The SDK's SendRequest (used by all RPC methods) calls waitNotificationsUpTo after
// receiving the response, which waits for the processNotifications goroutine to finish
// processing queued notifications. If c.mu were held during the RPC, any notification
// callback that tries to acquire c.mu would deadlock, preventing waitNotificationsUpTo
// from completing.
func (c *ACPConn) reapplyConfigOption(ctx context.Context, acpSID, configID, value string) {
	if value == "" || !c.alive || !c.isAliveLocked() {
		return
	}
	// Never re-send a config the agent already rejected as unknown
	// (e.g. thinkingEffort) — it would only produce a failing RPC on every resume.
	if c.IsConfigUnsupported(configID) {
		slog.Debug("acp conn: skipping reapply of unsupported config", "config_id", configID, "value", value, "clawbench_sid", c.clawbenchSID)
		return
	}
	reapplyStart := time.Now()
	slog.Info("acp conn: reapplyConfigOption starting", "config_id", configID, "value", value, "clawbench_sid", c.clawbenchSID)
	c.mu.Unlock()
	var reapplyErr error
	// A boolean option must go out as a JSON boolean, not the string "false".
	// Measured against a live codebuddy: `session/set_config_option` with
	// `value: "false"` on the `multitask` option is refused with -32602
	// ("Invalid value type for config option multitask: expected boolean"), so
	// a user who turned Multitask off silently got it back after every resume.
	// The turn-start path (applyExtraConfigOptionsAtTurn) already types the
	// request from the advertised option; this path must do the same.
	if c.configOptionIsBoolean(configID) {
		parsed, ok := parseBoolConfigValue(value)
		if !ok {
			// A stored value that is not a boolean cannot be expressed on the
			// wire at all; re-sending it would fail on every resume. Return
			// WITHOUT marking it set — the log must not claim a value the agent
			// never received.
			c.mu.Lock()
			slog.Warn("acp conn: skipping reapply of non-boolean value for boolean config",
				"config_id", configID, "value", value, "clawbench_sid", c.clawbenchSID)
			return
		}
		reapplyErr = c.setSessionConfigOptionBool(ctx, acpSID, configID, parsed)
	} else {
		reapplyErr = c.setSessionConfigOption(ctx, acpSID, configID, value)
	}
	c.mu.Lock()
	slog.Info("acp conn: reapplyConfigOption done", "config_id", configID, "value", value, "clawbench_sid", c.clawbenchSID, "elapsed", time.Since(reapplyStart), "error", reapplyErr)
	if c.alive && !isInvalidConfigValue(reapplyErr) {
		// Record the value even when the agent rejected it for a NON-value reason
		// (transport/timeout): the cached value is the one the agent is known to
		// hold, so shouldSetConfig dedups until it actually changes. A value the
		// agent explicitly refused (e.g. an effort the resumed model does not
		// offer) is NOT recorded — otherwise the retry is suppressed forever and
		// the session keeps reporting a level the agent never accepted (#552).
		c.markConfigSet(configID, value)
		// Write the re-applied value back into the SESSION cache too. Without
		// this the cache keeps whatever the agent announced while resume was in
		// flight, and every consumer of the cache — EmitSessionStateEvents,
		// injectSessionMetadata, GET /api/ai/chat — keeps reporting the agent's
		// default even though the agent has just accepted the user's value.
		//
		// This is not hypothetical: measured on the wire against a live
		// codebuddy process, session/resume makes the agent announce its OWN
		// persisted mode (config_option_update currentValue="default" ~200ms
		// before the resume response arrives). The notification handler applies
		// it as an authoritative change (it is one — the agent really is on
		// "default" at that instant), so by the time this function re-sends
		// "bypassPermissions" the cache says "default". MergeResumedSessionState
		// then preserves that value over the resume response's own default,
		// emitting mode_update=default, which the client persists back into
		// context_state — so the user's mode is lost on both the chip and the
		// next turn's prompt.
		if category := c.configCategoryForWireIDLocked(configID); category != "" {
			c.UpdateCachedCurrent(category, value)
		}
		slog.Info("acp conn: re-applied config after resume", "config_id", configID, "value", value, "clawbench_sid", c.clawbenchSID)
	}
}

// configOptionIsBoolean reports whether the agent advertised configID as a
// boolean option in THIS session (the resume path needs the typed request).
//
// Only the agent's generic options can be boolean: mode/model/effort are
// string-valued by contract, so an id that is not in the extras list answers
// false and keeps the historical string request.
//
// Takes stateMu (a leaf lock) via GetExtraConfigOptions, so it is safe to call
// while holding c.mu.
func (c *ACPConn) configOptionIsBoolean(configID string) bool {
	for _, opt := range c.GetExtraConfigOptions() {
		if opt.ConfigID == configID {
			return opt.Type == "boolean"
		}
	}
	return false
}

// isAliveLocked checks if the connection is still alive (must hold c.mu).
//
// Two independent conditions, because either can fail on its own:
//
//   - The SDK connection is not done. This catches a closed pipe.
//   - The OS still has the process. This catches a process that exited while
//     its pipe stayed open, so the SDK never observes EOF and c.conn.Done()
//     never fires — typically because an orphaned grandchild (e.g. an MCP
//     server spawned by the agent) inherited the write end of stdout/stderr.
//     Without this check such a connection is reused indefinitely and every
//     prompt fails against a process that no longer exists.
//
// Limits worth knowing before extending this:
//
//   - A zombie (exited, not yet reaped) still answers signal 0, and a reused
//     PID would look alive. Neither is distinguishable from a live process by
//     PID alone; the check is a cheap improvement, not a guarantee.
//   - It does NOT detect a wedged-but-running agent (event loop stopped,
//     process alive). That is the shape of the incident this area was
//     investigated for, and it is handled after the fact by the empty-turn
//     detection in acp_conn_prompt.go, which respawns the agent.
//
// Deliberately NOT an idle/heartbeat timeout. An agent legitimately goes quiet
// for minutes while a long tool runs, and Prompt must never be given a timeout
// (see acp_pool.go) — a quiet-but-healthy agent must stay reusable.
func (c *ACPConn) isAliveLocked() bool {
	if c.conn == nil {
		return false
	}
	select {
	case <-c.conn.Done():
		return false
	default:
	}
	if c.cmd != nil && c.cmd.Process != nil && !agentProcessAlive(c.cmd.Process.Pid) {
		slog.Warn("acp conn: agent process no longer exists, treating connection as dead",
			"clawbench_sid", c.clawbenchSID, "pid", c.cmd.Process.Pid)
		return false
	}
	return true
}

// killProcessLocked kills the agent subprocess and waits for it to exit.
// Must be called with c.mu held; temporarily releases c.mu during Wait().
func (c *ACPConn) killProcessLocked() {
	if c.cmd == nil || c.cmd.Process == nil {
		return
	}

	oldCmd := c.cmd
	oldFilter := c.stdoutFilter
	c.stdoutFilter = nil
	c.rawRPC = nil
	c.mu.Unlock()
	c.reapProcess(oldCmd, oldFilter)
	c.mu.Lock()
	if c.cmd == oldCmd {
		c.cmd = nil
	}
	c.alive = false
	c.aliveNow.Store(false)
	c.clearBackgroundStateLocked()
	c.conn = nil
	c.client = nil
	c.stderrCapture = nil
	c.acpSID = ""
}

// spawnLocked spawns the agent process and initializes the connection (must hold c.mu).
//
// On failure the connection is left in a clean, explicitly-dead state via
// markSpawnFailedLocked (see the deferred cleanup below) so a later
// ensureAliveWithSession cannot mistake it for a reusable connection.
//
//nolint:gocyclo,gocognit // complex spawn logic with multiple sequential setup steps; the failure-cleanup defer is part of that sequence
func (c *ACPConn) spawnLocked(ctx context.Context) (err error) {
	// A failed spawn must not leave the connection looking alive. The
	// assignments that would normally clear this state (c.cmd/c.conn/c.client/
	// c.alive/c.startedAt) all sit AFTER Initialize succeeds, so without this
	// defer every early return below would leave the PREVIOUS connection's
	// fields in place — while the kill-old-process step above had already
	// cleared c.cmd. Because isAliveLocked() skips its process probe when c.cmd
	// is nil, such a connection reported alive if its Done() had not fired yet,
	// and the next ensureAliveWithSession reused it instead of respawning.
	//
	// A defer (rather than cleanup at each return site) keeps this true for
	// future early returns added to this function.
	defer func() {
		if err != nil {
			c.markSpawnFailedLocked()
		}
	}()

	// Kill any existing process first
	if c.cmd != nil && c.cmd.Process != nil {
		killStart := time.Now()
		if c.conn != nil && c.acpSID != "" {
			cancelCtx, cancelCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = c.conn.Cancel(cancelCtx, acp.CancelNotification{SessionId: acp.SessionId(c.acpSID)})
			cancelCancel()
		}
		oldCmd := c.cmd
		oldFilter := c.stdoutFilter
		c.stdoutFilter = nil
		c.rawRPC = nil
		c.mu.Unlock()
		c.reapProcess(oldCmd, oldFilter)
		c.mu.Lock()
		slog.Info("acp perf: spawnLocked.kill_old_process", "clawbench_sid", c.clawbenchSID, "elapsed", time.Since(killStart))
		if c.cmd == oldCmd {
			c.cmd = nil
		}
	}

	// Reset cached config values — the new process doesn't know about prior settings.
	c.resetLastSetConfig()

	cmdParts := strings.Fields(c.agent.AcpCommand)
	if len(cmdParts) == 0 {
		return fmt.Errorf("acp: no acp_command configured for agent %q", c.agent.ID)
	}

	cmdName := cmdParts[0]
	cmdArgs := cmdParts[1:]

	// Backend-specific spawn customization (extra argv/env). The hook is
	// resolved by backend id — not by the command's first token — because
	// AcpCommand is user-editable and its first token is not a stable identity.
	spawnHooks := acpSpawnHooks(c.agent.Backend)
	spawnCtx := ACPSpawnContext{
		Agent:          c.agent,
		SessionID:      c.clawbenchSID,
		MCPServerCount: len(model.ConfigInstance.MCP.Servers),
	}
	if spawnHooks != nil && spawnHooks.Args != nil {
		if extra := spawnHooks.Args(spawnCtx); len(extra) > 0 {
			cmdArgs = append(cmdArgs, extra...)
		}
	}

	cmd := exec.CommandContext(context.Background(), cmdName, cmdArgs...)
	cmd.Dir = c.cwd // project working directory for this ACP session
	slog.Info("acp conn: spawnLocked setting cmd.Dir",
		slog.String("clawbench_sid", c.clawbenchSID),
		slog.String("cmd_dir", c.cwd),
		slog.String("cmd_dir_empty", func() string {
			if c.cwd == "" {
				return "YES - will inherit server CWD!"
			}
			return "no"
		}()))
	// Server environment, plus the user's shell startup exports when the
	// opt-in shell_env.inherit setting is on (issue #619).
	cmd.Env = agentProcessEnv()
	cmd.Env = append(cmd.Env, OrphanChildEnvVar)

	// Model provider environment. Resolved from the live agent (c.agent is a
	// creation-time snapshot; a re-binding after the pool entry was created
	// must still reach this spawn). Failure aborts the spawn instead of letting
	// the process fall back to its own credentials silently.
	providerAgent := c.agent
	if live := model.GetAgent(c.agent.ID); live != nil {
		providerAgent = live
	}
	providerEnv, provErr := providerEnvForAgentID(providerAgent.ID, providerAgent.Backend)
	if provErr != nil {
		return fmt.Errorf("acp: model provider: %w", provErr)
	}
	if len(providerEnv) > 0 {
		cmd.Env = append(cmd.Env, providerEnv...)
		slog.Info("acp conn: injected model provider environment",
			slog.String("agent_id", providerAgent.ID),
			slog.String("backend", providerAgent.Backend),
			slog.Any("env", model.RedactProviderEnv(providerEnv)))
	}
	// Backend-specific environment (see ACPSpawnHooks). Same resolution as the
	// argv hook above.
	if spawnHooks != nil && spawnHooks.Env != nil {
		if extra := spawnHooks.Env(spawnCtx); len(extra) > 0 {
			cmd.Env = append(cmd.Env, extra...)
		}
	}
	// Put the ACP process in its own process group so we can kill the
	// entire tree (npx + child claude process) when closing the connection.
	// Without this, killing npx leaves the claude child alive, which holds
	// the stdout/stderr pipes open and causes cmd.Wait() to hang.
	setProcessGroup(cmd)

	if nodeOpts := os.Getenv("NODE_OPTIONS"); nodeOpts != "" {
		cmd.Env = append(cmd.Env, "NODE_OPTIONS="+nodeOpts+" --report-on-fatalerror --report-on-signal --report-directory=/tmp/node-reports")
	} else {
		cmd.Env = append(cmd.Env, "NODE_OPTIONS=--report-on-fatalerror --report-on-signal --report-directory=/tmp/node-reports")
	}

	// On Termux, a CLI whose shebang names an interpreter that is missing here
	// (#!/usr/bin/env node) is run through the Termux shell instead, because
	// Go's raw exec bypasses libtermux-exec's rewrite (issue #835). The helper
	// reads PATH from the final env; it is a no-op on every other host.
	applyTermuxCommand(cmd, cmdName, cmdArgs, cmd.Env)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("acp: stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("acp: stdout pipe: %w", err)
	}
	stderrCapture := newStderrTailBuffer(stderrBufferLimit)
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("acp: stderr pipe: %w", err)
	}
	// Do NOT assign cmd.Stderr here. StderrPipe() has already set it to the
	// write end of the pipe we drain; overwriting it with the ring buffer makes
	// os/exec create a SECOND pipe and feed the buffer from its own io.Copy
	// goroutine — while our Drain reads the first pipe and gets EOF immediately.
	// WaitDrained then answers "drained" before anything was copied, so the tail
	// read below is a race (it lost on a macOS runner: the quoted stderr came
	// back empty and the failure lost its only explanation).
	//
	// The ring buffer is read through stderrCapture.tail() at the call sites
	// that already hold it, not by looking at cmd.Stderr.
	stderrCapture.SetPipe(stderrPipe)

	spawnStart := time.Now()
	slog.Info("acp conn: spawning agent process",
		slog.String("agent_id", c.agent.ID),
		slog.String("clawbench_sid", c.clawbenchSID),
		slog.String("command", cmdName),
		slog.String("args", fmt.Sprintf("%v", cmdArgs)),
		slog.String("cmd.Dir", cmd.Dir))

	if startErr := cmd.Start(); startErr != nil {
		_ = stderrCapture.Close()
		return fmt.Errorf("acp: start: %w", startErr)
	}
	go stderrCapture.Drain(stderrPipe)
	slog.Info("acp perf: spawnLocked.cmd.Start", "agent_id", c.agent.ID, "clawbench_sid", c.clawbenchSID, "pid", cmd.Process.Pid, "elapsed", time.Since(spawnStart))

	// The old process is gone, and with it every task and turn it ran.
	c.clearBackgroundStateLocked()
	client := newConnClient(c)
	client.detachBackground = getBackgroundDetach(c.clawbenchSID)

	// Wrap stdout to fix common ACP protocol violations:
	// - some agents return string IDs ("1") for numeric requests (1)
	// - Some agents emit terminal escape sequences on stdout
	stdoutFilter := newACPStdoutFilter(stdoutPipe)

	conn := acp.NewClientSideConnection(client, stdinPipe, stdoutFilter)
	// Deliberately NOT calling conn.SetLogger here. The SDK's SetLogger writes
	// c.logger without synchronization (connection.go:125) while receive() —
	// started by NewClientSideConnection above — reads it via loggerOrDefault()
	// (connection.go:128). Setting it after construction is therefore a data
	// race that `go test -race ./internal/ai` reports intermittently, failing
	// whichever unrelated test happens to be running.
	//
	// The call is also redundant: loggerOrDefault() falls back to
	// slog.Default(), which is exactly what was being passed. Production sets
	// slog.Default once at startup (cmd/server/main.go), before any connection
	// exists, so SDK diagnostics still reach the same handler.

	// Raw calls: private methods the typed surface does not model (CodeBuddy's
	// session/steer). They ride the SDK's own connection, so no side channel.
	rawRPC := newACPRawRPC(conn)

	// Messages the SDK cannot use (unknown method, undecodable session/update
	// variant) come back through this hook instead of being parsed off stdout.
	conn.SetUnhandledHandler(client.handleUnhandledNotification)

	initCtx, initCancel := context.WithTimeout(ctx, acpInitializeTimeout)
	defer initCancel()

	initStart := time.Now()
	initResp, err := conn.Initialize(initCtx, buildInitializeRequest(c.agent, client.detachBackground))
	if err != nil {
		stdoutFilter.Close()
		_ = cmd.Process.Kill()
		// Quote the child's own stderr. An agent that refuses to start (missing
		// runtime, wrong Node version, broken install) exits during the
		// handshake, and its one useful line is the only thing that separates
		// "this machine cannot run the CLI" from a transient disconnect. Without
		// it the operator sees "peer disconnected before response" and has to
		// reproduce the spawn by hand to learn why.
		//
		// Wait for the drain FIRST, and only close the read end if it is still
		// parked: the bytes the child wrote just before exiting are still in the
		// pipe, and closing it first throws them away (the drain then reads EOF
		// with an empty ring, so the quoted tail is empty — measured on a loaded
		// macOS runner). A descendant that inherited the write end keeps the
		// drain parked, which is what the close below is for.
		if !stderrCapture.WaitDrained(stderrDrainGrace) {
			_ = stderrCapture.Close()
			stderrCapture.WaitDrained(stderrDrainAfterClose)
		}
		stderrTail := stderrCapture.tail()
		if stderrTail != "" {
			err = fmt.Errorf("%w (agent stderr: %s)", err, stderrTail)
		}
		// Distinguish "the agent never came up" from a generic handshake error.
		// The SDK renders the deadline as InternalError(-32603) with
		// "context deadline exceeded" in its data, which isACPPeerDisconnected
		// would otherwise classify as a retryable disconnect — retrying the
		// same handshake just burns a second full timeout.
		//
		// One log line per failure, not two: the two cases are the same event
		// (the child never answered) and differ only in whether it exited by
		// itself or was still hanging when the budget ran out. The stderr tail
		// is carried by both because it is the only part that says WHY.
		agentID := ""
		if c.agent != nil {
			agentID = c.agent.ID
		}
		if initCtx.Err() == context.DeadlineExceeded {
			slog.Warn("acp conn: agent initialize timed out, not retryable",
				"agent_id", agentID, "clawbench_sid", c.clawbenchSID,
				"timeout", acpInitializeTimeout, "stderr_tail", stderrTail)
			return &acpInitTimeoutError{agentID: agentID, timeout: acpInitializeTimeout, cause: err}
		}
		slog.Error("acp conn: agent exited during initialize",
			"agent_id", agentID, "clawbench_sid", c.clawbenchSID,
			"error", err, "stderr_tail", stderrTail)
		return fmt.Errorf("acp: initialize: %w", err)
	}

	// Use protocol identity rather than a user-facing backend or model name.
	client.mu.Lock()
	client.expectTaskFollowup, _ = MetaAny(initResp.AgentCapabilities.Meta)["clawbench/asyncTaskFollowup"].(bool)
	if info := initResp.AgentInfo; info != nil {
		client.trackFiniteCommands = info.Name == "Antigravity ACP Server"
		if info.Name == "@agentclientprotocol/claude-agent-acp" {
			client.expectTaskFollowup = true
		}
	}
	client.mu.Unlock()
	slog.Info("acp perf: spawnLocked.Initialize", "agent_id", c.agent.ID, "clawbench_sid", c.clawbenchSID, "protocol_version", initResp.ProtocolVersion, "elapsed", time.Since(initStart))

	// Extract ListSessions capability from ACP Initialize.
	// LoadSession is NOT written from the ACP response — BackendSpec.ACPLoadSession
	// is the authoritative source (the Initialize report may be unreliable).
	if c.agent != nil && c.agent.ID != "" {
		reg := GetAgentCapabilityRegistry()
		listSessions := initResp.AgentCapabilities.SessionCapabilities.List != nil
		deleteSession := initResp.AgentCapabilities.SessionCapabilities.Delete != nil
		// session/fork is an UNSTABLE capability field: some agents implement the
		// method and never advertise it. Record the advertisement anyway (it is
		// the pre-probe answer on a fresh install) and let the probe settle it.
		forkSession := initResp.AgentCapabilities.SessionCapabilities.Fork != nil
		// MCP transports. stdio is mandatory in the spec and never advertised;
		// http/sse are optional and MUST gate what we send — codex-acp throws
		// invalidRequest for an sse server it does not support, which fails the
		// whole session/new rather than degrading.
		//
		// Record the ADVERTISED value only. The BackendSpec override for
		// backends that support HTTP without advertising it is applied on read
		// (GetMCPCapabilities), so there is exactly one place that decides what
		// we send — see its doc comment for why.
		mcpHTTP := initResp.AgentCapabilities.McpCapabilities.Http
		mcpSSE := initResp.AgentCapabilities.McpCapabilities.Sse
		reg.UpdateListSessions(c.agent.ID, listSessions, c.CapabilityOrigin())
		reg.UpdateDeleteSession(c.agent.ID, deleteSession, c.CapabilityOrigin())
		reg.UpdateForkSession(c.agent.ID, forkSession, c.CapabilityOrigin())
		reg.UpdateMCPCapabilities(c.agent.ID, mcpHTTP, mcpSSE, c.CapabilityOrigin())
		slog.Info("acp conn: extracted capabilities from Initialize",
			"agent_id", c.agent.ID,
			"loadSession", "skipped (use BackendSpec)",
			"listSessions", listSessions,
			"deleteSession", deleteSession,
			"forkSession", forkSession,
			"mcpHTTP", mcpHTTP,
			"mcpSSE", mcpSSE)
	}

	// Pre-scan CodeBuddy plugin commands to work around the AvailableCommandsUpdate
	// race condition (issue #383). Plugin skills aren't available at NewSession time
	// because CodeBuddy's PluginManager hasn't finished loading yet. Scanning the
	// plugin cache directory pre-populates the registry so EmitCommandsUpdate can
	// include plugin commands from the start.
	if scanBackend := LookupPluginCommandsFn; scanBackend != nil {
		scan := scanBackend(c.agent.Backend)
		if pluginCmds := scanOrNil(scan); len(pluginCmds) > 0 {
			agentID := c.agent.ID
			existing := GetAgentCapabilityRegistry().GetCommands(agentID)
			merged := MergeCommands(existing, pluginCmds)
			GetAgentCapabilityRegistry().UpdateCommands(agentID, merged, c.CapabilityOrigin())
			client.MergeCommandsFromScan(pluginCmds)
			slog.Info("acp: pre-scanned CodeBuddy plugin commands",
				"agent", agentID, "plugin_count", len(pluginCmds), "merged_count", len(merged))
		}
	}

	// Pre-scan this agent's own native skills and register them as slash
	// commands, when the backend does NOT load its own skill directory.
	//
	// Only the agent's OWN skills are registered: a skill injected from another
	// agent's directory (or a user/git source) is not executable by this
	// agent's slash mechanism, so listing it in the / menu would be a dead
	// entry. The system-prompt table — which carries every source — is built
	// separately in service.AppendSkillsSection.
	if spec := model.FindSpecByBackend(c.agent.Backend); spec != nil && !spec.AutoLoadsNativeSkills {
		if own := skill.Global().OwnNative(c.agent.ID); len(own) > 0 {
			agentID := c.agent.ID
			skillCmds := skillCommands(own)
			existing := GetAgentCapabilityRegistry().GetCommands(agentID)
			merged := MergeCommands(existing, skillCmds)
			GetAgentCapabilityRegistry().UpdateCommands(agentID, merged, c.CapabilityOrigin())
			client.MergeCommandsFromScan(skillCmds)
			slog.Info("acp: registered native skills as commands",
				"agent", agentID, "skill_count", len(own), "command_count", len(skillCmds))
		}
	}

	c.cmd = cmd
	c.conn = conn
	c.client = client
	c.stdoutFilter = stdoutFilter
	c.stderrCapture = stderrCapture
	c.rawRPC = rawRPC
	c.acpSID = "" // cleared on respawn — will be set by ensureAliveWithSession
	c.alive = true
	c.aliveNow.Store(true)
	c.lastUsed = time.Now()
	c.startedAt = time.Now()
	c.cmdWaitOnce = sync.Once{}
	c.cmdWaitState = nil

	go c.watchProcessDeath(conn)

	// Learn whether session/delete actually works (issue #707): the advertised
	// capability is not the truth for every agent (CodeBuddy implements it
	// without advertising it). Runs here, right after Initialize, because this
	// is the one place a fresh raw channel exists; the result is agent-level and
	// cached, so only a new process pays for it.
	refreshDeleteSessionCapability(ctx, c, c.agent.ID)
	return nil
}

// watchProcessDeath monitors the ACP connection and marks it as dead
// when the agent process exits or the connection drops.
func (c *ACPConn) watchProcessDeath(conn *acp.ClientSideConnection) {
	<-conn.Done()

	c.mu.Lock()
	if c.conn != conn {
		c.mu.Unlock()
		return
	}
	c.clearBackgroundStateLocked()
	if c.alive {
		c.alive = false
		c.aliveNow.Store(false)
		if c.agent != nil && c.agent.ID != "" {
			GetAgentCapabilityRegistry().MarkStale(c.agent.ID)
		}
	}
	// Cancel any pending prompt to unblock conn.Prompt call
	if c.promptCancel != nil {
		c.promptCancel()
		c.promptCancel = nil
	}
	agentID := ""
	if c.agent != nil {
		agentID = c.agent.ID
	}
	c.mu.Unlock()

	// Collect crash diagnostics outside the lock
	diag := c.collectCrashDiagnostics()

	if diag.ExitCode == 0 && diag.Signal == "" {
		slog.Info(
			"acp conn: agent process exited",
			"agent_id", agentID,
			"clawbench_sid", c.clawbenchSID,
			"exit_code", diag.ExitCode,
			"uptime", diag.Uptime.Round(time.Second),
		)
	} else {
		slog.Error(
			"acp conn: agent process died",
			"agent_id", agentID,
			"clawbench_sid", c.clawbenchSID,
			"exit_code", diag.ExitCode,
			"signal", diag.Signal,
			"uptime", diag.Uptime.Round(time.Second),
			"ppid", diag.ParentPID,
			"rss_mb", diag.VMRSSKB/1024,
			"fds", diag.FDCount,
			"stderr_tail", diag.StderrTail,
		)
	}

	c.resetLastSetConfig()
}

// CancelTurn cancels the current in-progress prompt turn.
func (c *ACPConn) CancelTurn(ctx context.Context) {
	c.mu.Lock()
	conn := c.conn
	acpSID := c.acpSID
	c.mu.Unlock()

	if conn != nil && acpSID != "" {
		_ = conn.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(acpSID)})
	}
}

// SetSessionConfigOption sets a config option for this session.
// Also updates cached state so re-emitted WS events reflect the new value.
//
// configID is the agent-facing (wire) config-option id as sent on the wire —
// for well-known categories it is resolved through the agent's advertised ids
// first (see resolveWireConfigID), so callers may pass either the historical
// hardcoded id (e.g. "thinkingEffort") or the internal category key
// ("thought_level") and the actual RPC still uses what the agent advertised
// (e.g. claude-agent-acp's "effort"). Dedup/unsupported tracking keys on the
// resolved wire id, so a rejection under one spelling is not bypassed by
// sending under another (issue #429).
func (c *ACPConn) SetSessionConfigOption(ctx context.Context, configID, value string) {
	c.applySessionConfigOption(ctx, configID, value, func(ctx context.Context, acpSID, wireID string) error {
		return c.setSessionConfigOption(ctx, acpSID, wireID, value)
	})
}

// SetSessionConfigOptionBool sets a boolean config option. The agent must have
// advertised the option with `type: "boolean"`; the wire request uses the
// boolean variant of session/set_config_option, not a value id.
func (c *ACPConn) SetSessionConfigOptionBool(ctx context.Context, configID string, value bool) {
	c.applySessionConfigOption(ctx, configID, strconv.FormatBool(value), func(ctx context.Context, acpSID, wireID string) error {
		return c.setSessionConfigOptionBool(ctx, acpSID, wireID, value)
	})
}

// applySessionConfigOption is the shared bookkeeping for select and boolean
// options: resolve the wire id, dedup, send, and only record a value the agent
// accepted.
func (c *ACPConn) applySessionConfigOption(ctx context.Context, configID, value string, send func(context.Context, string, string) error) {
	category, wireID := c.resolveConfigCategory(configID)
	if !c.shouldSetConfig(wireID, value) {
		slog.Debug("acp conn: SetSessionConfigOption skipped (unchanged)", "config_id", wireID, "value", value, "clawbench_sid", c.clawbenchSID)
		return
	}

	c.mu.Lock()
	acpSID := c.acpSID
	c.mu.Unlock()

	if acpSID == "" {
		slog.Debug("acp conn: SetSessionConfigOption: no session", "clawbench_sid", c.clawbenchSID)
		return
	}

	wasUnsupported := c.IsConfigUnsupported(wireID)

	err := send(ctx, acpSID, wireID)

	nowUnsupported := c.IsConfigUnsupported(wireID)

	if nowUnsupported {
		return
	}

	_ = wasUnsupported

	// A REJECTED value must not be recorded as the session's current setting.
	//
	// Recording it anyway was a silent lie (issue #552): OpenCode answers
	// "Invalid params: effort not found: low" for a level the newly selected
	// model does not offer, and the old code still marked it set and wrote it to
	// the cached current. GET /api/ai/chat and the WS re-emit then reported a
	// level the agent was not using, and shouldSetConfig's dedup meant the
	// rejected value was never retried — so the display stayed wrong for the
	// rest of the session while the agent silently ran its own default.
	if err != nil {
		if isInvalidConfigValue(err) {
			slog.Warn("acp conn: agent rejected config value, keeping its own",
				"config_id", wireID, "value", value,
				"clawbench_sid", c.clawbenchSID, "error", err)
			return
		}
		// Any other failure (timeout, dropped peer) is also not a success, but
		// those paths already mark the connection dead; recording the value
		// keeps the next resume from re-sending it needlessly.
	}

	c.markConfigSet(wireID, value)

	// Keep the session-level cached current value in sync so re-emitted WS
	// events reflect the new selection. UpdateCachedCurrent already dispatches
	// on the category, including agent-specific ones (the currentSelections
	// map) — a switch here would silently drop them.
	c.UpdateCachedCurrent(category, value)
}

// isInvalidConfigValue reports whether the agent rejected a config VALUE (as
// opposed to the option itself being unknown, or the call failing for transport
// reasons).
//
// OpenCode answers -32602 with "Invalid params: effort not found: low" when the
// selected model does not offer that level. ACP has no dedicated error code for
// this, so the wording is the only signal — kept narrow on purpose: matching
// every -32602 would also swallow genuine protocol errors that the caller must
// still see.
func isInvalidConfigValue(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") && strings.Contains(msg, "invalid params")
}

// resolveConfigCategory maps a caller-supplied config id (historical hardcoded
// spelling or internal category key) to the connection's wire id for the
// option. Returns (internalCategory, wireID) where wireID is what the agent
// advertised (falling back to the historical spelling when unknown), so
// dedup/unsupported bookkeeping stays on the single id actually sent on the
// wire.
func (c *ACPConn) resolveConfigCategory(configID string) (category, wireID string) {
	switch configID {
	case "mode":
		return "mode", c.resolveWireConfigID("mode", "mode")
	case "thought_level", "thinkingEffort", "thinking_effort":
		return "thought_level", c.resolveWireConfigID("thought_level", "thinkingEffort")
	case "model":
		return "model", c.resolveWireConfigID("model", "model")
	default:
		// Unknown agent-specific category: send under the literal id. The
		// session cache key is the wire id itself (category==wireID is only
		// used by the well-known cases above).
		return configID, configID
	}
}

// configCategoryForWireIDLocked is the category-only half of
// resolveConfigCategory, for callers that already hold c.mu (resolveWireConfigID
// would self-deadlock there, and wireConfigIDs is guarded by c.mu).
//
// It accepts both spellings because reapplyConfigOption receives an
// already-resolved wire id: for well-known categories that is the agent's own id
// (e.g. "mode", or claude-agent-acp's "effort"), which is not always the
// internal category key.
func (c *ACPConn) configCategoryForWireIDLocked(configID string) string {
	switch configID {
	case "mode", "model":
		return configID
	case "thought_level", "thinkingEffort", "thinking_effort":
		return "thought_level"
	}
	// An agent that advertises a non-standard id for one of our categories
	// (mergeWireConfigIDs stores it under the internal key). Match it back so
	// the cache write still lands on the right field.
	for category, wireID := range c.wireConfigIDs {
		if wireID != "" && wireID == configID {
			return category
		}
	}
	return ""
}

// setSessionConfigOption sets a config option and returns the agent's error, if
// any. The error is not fatal (a rejected value must not abort the turn) but the
// caller needs it to avoid recording a rejected value as the session's current
// setting — see SetSessionConfigOption.
func (c *ACPConn) setSessionConfigOption(ctx context.Context, acpSessionID, configID, value string) error {
	return c.setSessionConfigOptionRequest(ctx, acpSessionID, configID, value, acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(acpSessionID),
			ConfigId:  acp.SessionConfigId(configID),
			Value:     acp.SessionConfigValueId(value),
		},
	})
}

func (c *ACPConn) setSessionConfigOptionBool(ctx context.Context, acpSessionID, configID string, value bool) error {
	return c.setSessionConfigOptionRequest(ctx, acpSessionID, configID, strconv.FormatBool(value), acp.SetSessionConfigOptionRequest{
		Boolean: &acp.SetSessionConfigOptionBoolean{
			SessionId: acp.SessionId(acpSessionID),
			ConfigId:  acp.SessionConfigId(configID),
			Type:      "boolean",
			Value:     value,
		},
	})
}

func (c *ACPConn) setSessionConfigOptionRequest(ctx context.Context, acpSessionID, configID, value string, req acp.SetSessionConfigOptionRequest) error {
	c.mu.Lock()
	conn := c.conn
	alive := c.alive && c.isAliveLocked()
	hook := c.setConfigOptionFn
	typedHook := c.setConfigOptionRequestFn
	c.mu.Unlock()

	if conn == nil || !alive {
		slog.Debug("acp conn: skipping set_config_option on dead connection", "config_id", configID, "value", value)
		return nil
	}

	// Test override with the typed request: lets a test assert the JSON type of
	// the value (boolean vs string), which the string hook cannot express.
	if typedHook != nil {
		return typedHook(ctx, acpSessionID, req)
	}

	// Test override: record the (resolved) wire config id without an RPC.
	if hook != nil {
		hookErr := hook(ctx, acpSessionID, configID, value)
		if hookErr != nil {
			slog.Warn("acp conn: set_config_option hook failed", "config_id", configID, "value", value, "error", hookErr)
			return hookErr
		}
		return nil
	}

	slog.Info("acp conn: sending set_config_option", "config_id", configID, "value", value, "clawbench_sid", c.clawbenchSID, "acp_sid", acpSessionID)

	configCtx, configCancel := context.WithTimeout(ctx, 30*time.Second)
	defer configCancel()

	resp, err := conn.SetSessionConfigOption(configCtx, req)
	if err != nil {
		slog.Warn("acp conn: set_config_option failed", "config_id", configID, "value", value, "error", err)
		if isUnknownConfigOption(err) {
			c.lastSetConfigMu.Lock()
			if c.unsupportedConfigs == nil {
				c.unsupportedConfigs = make(map[string]bool)
			}
			c.unsupportedConfigs[configID] = true
			c.lastSetConfigMu.Unlock()
			slog.Info("acp conn: marking config as unsupported by agent", "config_id", configID, "value", value)
		}
		if isACPPeerDisconnected(err) {
			c.mu.Lock()
			c.alive = false
			c.aliveNow.Store(false)
			c.mu.Unlock()
			slog.Info("acp conn: set_config_option detected peer disconnect, marking dead", "config_id", configID, "value", value)
		}
		if configCtx.Err() == context.DeadlineExceeded {
			c.mu.Lock()
			c.alive = false
			c.aliveNow.Store(false)
			c.mu.Unlock()
			slog.Warn("acp conn: set_config_option timed out, marking connection dead",
				"config_id", configID, "value", value,
				"clawbench_sid", c.clawbenchSID, "acp_sid", acpSessionID)
		}
		return err
	}
	slog.Info("acp conn: set_config_option completed", "config_id", configID, "value", value)
	// The response carries the agent's full config state AFTER the change. That
	// is the authoritative per-model option list: OpenCode's thought_level
	// options depend on the selected model (glm offers low/high/max/default,
	// deepseek only high/max/default), so a list learned from a previous model
	// must not survive a switch. Without this, a stale wider list keeps
	// advertising levels the current model rejects.
	requestedModel := ""
	if configID == "model" {
		requestedModel = value
	}
	c.applyConfigOptionsFromSetResponse(resp.ConfigOptions, requestedModel)
	return nil
}

// applyConfigOptionsFromSetResponse refreshes the registry's option lists from
// a set_config_option response.
//
// Only the option LISTS are taken (the current value is applied by the caller
// through its own dedup bookkeeping). Every category present is updated, so a
// model switch that narrows the effort levels is reflected immediately.
func (c *ACPConn) applyConfigOptionsFromSetResponse(opts []acp.SessionConfigOption, requestedModel string) {
	if len(opts) == 0 {
		return
	}

	// Session-scoped generic options (codex's "fast-mode") are refreshed from
	// the same response: switching to a model without a fast tier REMOVES the
	// option, and leaving a stale toggle in the drawer would offer a choice the
	// agent rejects. Only when this response carries one, or the session already
	// had one — otherwise every agent would be flagged as "advertises extras"
	// and start emitting empty events on every turn.
	extras := c.refreshExtrasFromSetResponse(opts)

	agentID := c.AgentID()
	if agentID == "" {
		return
	}
	reg := GetAgentCapabilityRegistry()
	// Which model the levels belong to: the response's own model option is
	// authoritative; otherwise the model this call was SETTING (the cached
	// current value is only updated after the RPC returns, so it is still the
	// model we just left); otherwise whatever the session is known to run.
	modelID := c.modelIDFromConfigOptions(opts)
	if modelID == "" {
		modelID = requestedModel
	}
	if modelID == "" {
		modelID = c.GetCurrentModelID()
	}
	c.cacheExtrasForModel(agentID, modelID, extras)

	for _, opt := range opts {
		if opt.Select == nil || opt.Select.Category == nil {
			continue
		}
		category := string(*opt.Select.Category)
		if !isWellKnownConfigCategory(category) {
			// Session-scoped (codex's "model_config"): it belongs to THIS
			// connection, not the agent-level registry, which is shared by every
			// session and would leak the option into sessions on other models.
			continue
		}
		sel := buildSelectStateFromACPSelect(opt.Select, category)
		if sel.IsEmpty() {
			continue
		}
		switch category {
		case string(acp.SessionConfigOptionCategoryThoughtLevel):
			category = "thought_level"
			// Record it against the model it belongs to (issue #637): this is
			// the authoritative list for the model this session just switched
			// to, and every other session on that model should see it too.
			reg.UpdateThinkingEffortsForModel(agentID, modelID, levelsFromSelect(sel), c.CapabilityOrigin())
		case string(acp.SessionConfigOptionCategoryMode):
			category = "mode"
		case string(acp.SessionConfigOptionCategoryModel):
			category = "model"
		}
		reg.UpdateAvailableOptions(agentID, category, sel.Available, c.CapabilityOrigin())
	}
}

// refreshExtrasFromSetResponse updates the connection's generic option list from
// a set_config_option response and returns it.
//
// Only a response that carries options, or a session that already had one, may
// replace the list: an agent that omits the field must not be read as "the
// option is gone". A model switch that drops the option therefore clears it,
// while an unrelated option change leaves it alone.
func (c *ACPConn) refreshExtrasFromSetResponse(opts []acp.SessionConfigOption) []ExtraConfigOption {
	extras := extractExtraConfigOptions(opts)
	if len(extras) > 0 || c.HasExtraConfigOptions() {
		c.SetExtraConfigOptions(extras)
	}
	return extras
}

// cacheExtrasForModel records a NON-EMPTY generic option list under the model it
// belongs to (issue #746), so a NEW session on that model can render the tab
// before its first message.
//
// Only non-empty lists: a set_config_option response that does not restate the
// extras says nothing about the model's option set (some agents answer with only
// the changed option). Writing an empty list from such a response would erase a
// model's known options — the authoritative "this model offers none" signal
// comes from session/new, which does list configOptions (see
// applyExtractedState).
func (c *ACPConn) cacheExtrasForModel(agentID, modelID string, extras []ExtraConfigOption) {
	if agentID == "" || len(extras) == 0 {
		return
	}
	GetAgentCapabilityRegistry().UpdateExtraConfigOptions(agentID, modelID, extras, c.CapabilityOrigin())
}

// modelIDFromConfigOptions returns the model named by a config-option set, or
// "" when the agent answered with only the changed option.
//
// The set_config_option response carries the agent's state AFTER the change, so
// its model option names the model the thinking levels belong to. Callers fall
// back to the model they requested when it is absent.
func (c *ACPConn) modelIDFromConfigOptions(opts []acp.SessionConfigOption) string {
	for _, opt := range opts {
		if opt.Select != nil && opt.Select.Category != nil &&
			*opt.Select.Category == acp.SessionConfigOptionCategoryModel {
			return string(opt.Select.CurrentValue)
		}
	}
	return ""
}

// levelsFromSelect converts a SelectState's options into thinking-effort defs.
//
// The level is deliberately not copied: SelectState carries only {id, name},
// and levels are re-applied where a list is READ (see WithEffortLevels), so a
// stale or missing level here can never reach the client.
func levelsFromSelect(sel SelectState) []ThinkingEffortDef {
	levels := make([]ThinkingEffortDef, 0, len(sel.Available))
	for _, opt := range sel.Available {
		levels = append(levels, ThinkingEffortDef{ID: opt.ID, Name: opt.Name})
	}
	return levels
}
