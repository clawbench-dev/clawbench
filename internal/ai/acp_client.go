package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// ClawBenchACPClient implements the acp.Client interface to handle
// callbacks from ACP agents. It converts ACP session updates to
// ClawBench StreamEvents and forwards them via session routing.
//
// With connection pooling, a single ClawBenchACPClient is shared across
// all sessions on a connection. It uses sessionRoutes to demultiplex
// SessionUpdate notifications to the correct StreamEvent channel.
type ClawBenchACPClient struct {
	mu            sync.Mutex
	sessionRoutes map[string]chan<- StreamEvent // acpSessionID → streamCh
	// pumps holds each live route's event pump (see acp_pump.go). It is what
	// keeps a burst of ACP frames from overflowing the stream channel: the
	// notification goroutine enqueues, one goroutine drains in order.
	pumps                map[string]*sessionPump
	backgroundWork       map[string]*promptBackgroundWork
	backgroundTasks      map[string]struct{} // live AIR tasks, across prompts
	finishedTasks        map[string]struct{} // their ids once over, so a repeated start cannot revive one
	finishedTaskOrder    []string            // finishedTasks' insertion order, so the set can be trimmed to the newest N
	backgroundTurnTail   chan struct{}       // consumed of the newest adopted turn not fully consumed yet
	detachedSubagents    map[string]struct{} // detached subagent roots and their known child tools
	subagentToolParents  map[string]string   // toolCallId to parentToolUseId, including before detach
	promptDone           chan struct{}       // a foreground Prompt still owns its per-turn state
	backgroundCancelDone chan struct{}       // an adopted turn's session/cancel is being written
	detachBackground     bool                // fixed before Initialize
	lifetime             context.Context
	endLifetime          context.CancelFunc
	historySyncReserved  bool
	expectTaskFollowup   bool
	trackFiniteCommands  bool                   // enabled by the native Antigravity handshake
	commands             []acp.AvailableCommand // cached from available_commands_update
	// pendingElicitations tracks blocking `elicitation/create` requests (see
	// acp_elicitation.go). Keyed by the ask card id ("elic_…"), which is the
	// card's id in cardreq — the registry owns the wait and the answer comes in
	// through the ordinary answer endpoint.
	pendingElicitations map[string]*pendingElicitation
	// activeSessionID is the ACP session id of the turn currently streaming on
	// this connection. Elicitation requests carry no session id in the typed SDK
	// struct, and reading it off ACPConn would take ACPConn.mu from an inbound
	// request goroutine — the deadlock this client is careful to avoid. One
	// connection serves one session at a time, so the value set by
	// RegisterSession is the right one.
	activeSessionID string
	poolEntry       *ACPConn                      // reference to pool entry for cache updates (deprecated alias)
	connRef         *ACPConn                      // reference to ACPConn for cache updates
	debouncers      map[string]*toolCallDebouncer // acpSessionID → debouncer

	// cwd is the project working directory the agent process was spawned in
	// (cmd.Dir). Written once by spawnLocked before the connection starts, then
	// only read. It is a local copy on purpose: the fs handlers run on the
	// SDK's inbound-request goroutines and must NOT take ACPConn.mu, which RPCs
	// like NewSession hold while waiting — an agent that writes a file during
	// session/new would deadlock against it.
	cwd string

	// toolInputs caches the rawInput seen on tool_call / tool_call_update frames,
	// keyed by PermissionKey (sessionID + ":" + toolCallID). Some agents omit
	// rawInput from session/request_permission even though they sent it on the
	// preceding tool_call (Cursor: it encodes the command in the request's title
	// and leaves rawInput unset). RequestPermission falls back to this cache so
	// the approval card can still show WHAT the agent wants to run. Guarded by mu.
	toolInputs map[string]string

	// OpenCode v2 sub-agent attribution (see acp_opencode_children.go). Child
	// frames carry only the child session id + title, so the spawning `subagent`
	// tool call is matched by (session where the call ran, description) while the
	// child runs, and by the exact child session id once the tool result arrives.
	// Both maps are guarded by mu.
	subagentByTitle map[string]string // "<sessionID>\x00<description>" → toolCallID
	subagentByChild map[string]string // child session id → toolCallID

	// LoadSession replay buffer: during LoadSession, SessionUpdate messages
	// are collected here instead of being routed to WS stream channels.
	loadSessionBuf   []acp.SessionNotification
	loadSessionBufMu sync.Mutex

	// backgroundTurns holds the routes opened for agent-initiated turns
	// (CodeBuddy background_drain — see acp_background_turn.go). Keyed by ACP
	// session id and guarded by mu. Kept apart from sessionRoutes so the
	// terminal handler can tell "this route belongs to a turn the agent started"
	// from "this route belongs to the user's turn": only the former may be
	// closed by the agent's session_end frame.
	backgroundTurns map[string]*adoptedTurnBox

	// replayEndSeen records whether CodeBuddy's explicit "history replay end"
	// marker arrived during the current LoadSession replay. CodeBuddy brackets
	// its replay with session_info_update._meta["codebuddy.ai/historyReplay"] =
	// "start"/"end" (verified against a real process); the end marker is the
	// authoritative "replay complete" signal, so the load handler can stop
	// waiting instead of relying solely on a quiet-window heuristic. Atomic:
	// written on the SDK notification goroutine, read on the handler goroutine.
	replayEndSeen atomic.Bool

	// Terminal sessions for ACP terminal/* methods (see acp_terminal.go)
	termMu    sync.Mutex
	terminals map[string]*terminalSession // terminalId → session
	termSeq   atomic.Int64                // auto-increment ID for terminal IDs

	// extensionUpdateHandler, when set, receives session/update variants the
	// SDK cannot decode (see acp_ext.go). Guarded by mu. Nil by default:
	// reading a variant is a backend concern, wired per connection after the
	// client is created.
	extensionUpdateHandler func(ExtensionUpdate)
	// extensionNotificationHandler, when set, receives custom agent→client
	// notification methods the SDK does not dispatch (see acp_ext.go).
	// Guarded by mu, nil by default.
	extensionNotificationHandler func(ExtensionNotification)
}

// NewClawBenchACPClient creates a new ACP client with session routing support.
func NewClawBenchACPClient() *ClawBenchACPClient {
	lifetime, cancel := context.WithCancel(context.Background())
	return &ClawBenchACPClient{
		backgroundWork:      make(map[string]*promptBackgroundWork),
		backgroundTasks:     make(map[string]struct{}),
		lifetime:            lifetime,
		endLifetime:         cancel,
		sessionRoutes:       make(map[string]chan<- StreamEvent),
		pumps:               make(map[string]*sessionPump),
		pendingElicitations: make(map[string]*pendingElicitation),
		debouncers:          make(map[string]*toolCallDebouncer),
		terminals:           make(map[string]*terminalSession),
		toolInputs:          make(map[string]string),
		subagentByTitle:     make(map[string]string),
		subagentByChild:     make(map[string]string),
		backgroundTurns:     make(map[string]*adoptedTurnBox),
	}
}

// newConnClient builds the client for a freshly spawned connection, wiring the
// back-reference and the cwd snapshot the fs handlers resolve relative paths
// against (see resolveAgentPath). Caller holds c.mu.
func newConnClient(conn *ACPConn) *ClawBenchACPClient {
	client := NewClawBenchACPClient()
	client.connRef = conn
	client.cwd = conn.cwd
	return client
}

// RegisterSession registers a StreamEvent channel for an ACP session.
// Events from this session will be forwarded to ch.
// Must be called before sending a Prompt for this session.
func (c *ClawBenchACPClient) RegisterSession(acpSessionID string, ch chan<- StreamEvent) *promptBackgroundWork {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.registerSessionLocked(acpSessionID, ch)
}

func (c *ClawBenchACPClient) registerSessionLocked(acpSessionID string, ch chan<- StreamEvent) *promptBackgroundWork {
	// A user turn is taking the session over. End any agent-initiated turn still
	// being adopted: from here on its frames go to the user's reply, and what it
	// has said so far stays a reply of its own.
	if box, adopted := c.backgroundTurns[acpSessionID]; adopted {
		turn := box.Turn()
		// It is being ended here, not stalling; letting the watchdog run on
		// would fire against a route this function is about to replace.
		turn.stopWatchdog()
		c.endBackgroundTurnLocked(acpSessionID, turn, StreamEvent{Type: "done"})
	}
	c.sessionRoutes[acpSessionID] = ch
	// The event pump sits between the ACP notification goroutine and the turn's
	// channel: the notification goroutine only enqueues (never blocks, never
	// drops), one goroutine drains in order. Without it a burst of content
	// deltas overflows the 512-slot channel and the tail of the reply is lost —
	// from the screen AND from the DB, which is written by the same consumer.
	pump := c.installPumpLocked(acpSessionID, ch, nil, nil)
	work := newPromptBackgroundWork()
	work.expectFollowup = c.expectTaskFollowup
	if c.connRef != nil {
		c.connRef.promptBackground.Store(work)
	}
	if c.trackFiniteCommands {
		work.commands = &asyncCommandReply{commands: make(map[acp.ToolCallId]bool)}
	}
	c.backgroundWork[acpSessionID] = work
	c.activeSessionID = acpSessionID
	// A new turn begins for this session: drop the previous turn's per-session
	// merge state before installing the new debouncer (do not flush the old
	// debouncer: its route may already be gone; UnregisterSession owns that).
	if prev := c.debouncers[acpSessionID]; prev != nil && prev.mergeOutput.StartTurn != nil {
		prev.mergeOutput.StartTurn(acpSessionID)
	}
	c.debouncers[acpSessionID] = newToolCallDebouncerWithSinkForSession(acpSessionID, ch, pump.push, c.connRef)
	// Reset the tool-input cache for this session at the start of each turn: a
	// tool_call always precedes its permission request within the same turn, so
	// stale entries from earlier turns are dead weight on a long-lived connection.
	c.resetToolInputsLocked(acpSessionID)
	return work
}

func (c *ClawBenchACPClient) installPumpLocked(sid string, ch chan<- StreamEvent, stopped <-chan struct{}, abandon func()) *eventPump {
	pump := newEventPump(ch)
	pump.stopped = stopped
	// Low-frequency events (compaction signals, plugin hooks, config selects)
	// still write a channel; this relay feeds them into the same pump so they
	// cannot overtake queued content.
	relay := make(chan StreamEvent, streamChanSize)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case ev := <-relay:
				pump.push(ev)
			case <-done:
				return
			case <-stopped:
				return
			}
		}
	}()
	c.pumps[sid] = &sessionPump{pump: pump, relay: relay, done: done, abandon: abandon}
	return pump
}

// UnregisterSession removes the StreamEvent channel for an ACP session.
// Must be called after the Prompt for this session completes.
//
// A permission card that is still waiting for the user is NOT closed here.
// The card is closed by OWNERSHIP, not per producer: a card records the turn
// that opened it (internal/cardreq's SetOwnerLookup), and that turn closes it
// when it ends (internal/service/run_turn.go cancelTurnCards →
// cardreq.CancelByOwner). Doing it per producer here is exactly how the
// permission card slipped through before: several producers register cards and
// only one of them has this function on its path.
//
// A request that reaches the card registry AFTER its turn already ended gets
// NO owner, so no turn cleanup will ever close it — and that is deliberate:
// the ACP side is still waiting for the answer on this connection's inbound
// context (a background task the agent is running after it answered end_turn),
// so the user must still be able to approve or reject it. Such a card ends by
// being answered, expiring, or the ctx cancellation in RequestPermission when
// the connection goes away.
func (c *ClawBenchACPClient) UnregisterSession(acpSessionID string) {
	c.mu.Lock()
	// An adopted turn never went through Prompt, so the Prompt that owns this
	// call must not take its route away. Its consumer releases it instead.
	if sp := c.pumps[acpSessionID]; sp != nil && sp.abandon != nil {
		c.mu.Unlock()
		return
	}
	// Every way out of a prompt (cancel, error, a cruise reply that saw only the
	// first report) can leave subagents running, not just the detaching one.
	if work := c.backgroundWork[acpSessionID]; work != nil {
		work.mu.Lock()
		c.detachSubagentsLocked(work.subagents)
		work.mu.Unlock()
	}
	cleanup := c.removePromptRouteLocked(acpSessionID)
	c.mu.Unlock()
	cleanup()
}

func (c *ClawBenchACPClient) removePromptRouteLocked(acpSessionID string) func() {
	delete(c.sessionRoutes, acpSessionID)
	if c.connRef != nil {
		c.connRef.promptBackground.CompareAndSwap(c.backgroundWork[acpSessionID], nil)
	}
	delete(c.backgroundWork, acpSessionID)
	sp := c.pumps[acpSessionID]
	delete(c.pumps, acpSessionID)
	// A question still waiting on the user belongs to the turn that just ended.
	// Leaving it blocked would keep pendingElicitations > 0 and disable the
	// stall watchdog for the rest of the connection's life.
	closedCards := c.cancelElicitationsLocked(acpSessionID)

	// Flush and remove debouncer. The turn is over, so drop any per-session
	// output-merge state as well (the next turn starts from a clean table
	// instead of waiting for the agent to send a user_message_chunk).
	if deb, ok := c.debouncers[acpSessionID]; ok {
		deb.flushAll()
		if deb.mergeOutput.StartTurn != nil {
			deb.mergeOutput.StartTurn(acpSessionID)
		}
		delete(c.debouncers, acpSessionID)
	}
	return func() {
		// The pump drain and card settlement can block on the consumer or DB.
		if sp != nil {
			sp.pump.close()
			close(sp.done)
		}
		for _, ref := range closedCards {
			cardreq.Default().Cancel(ref.sessionID, ref.cardID)
		}
	}
}

// GetCommands returns the cached available commands from the last session/new.
func (c *ClawBenchACPClient) GetCommands() []acp.AvailableCommand {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.commands
}

// IsLoadSessionActive returns whether a LoadSession replay is in progress.
// Uses atomic load to avoid deadlocking with ACPConn.mu (see loadSessionActive docs).
func (c *ClawBenchACPClient) IsLoadSessionActive() bool {
	if c.connRef == nil {
		return false
	}
	return c.connRef.loadSessionActive.Load()
}

// GetAndClearLoadSessionBuf returns all collected SessionUpdate notifications
// from the LoadSession replay and clears the buffer.
func (c *ClawBenchACPClient) GetAndClearLoadSessionBuf() []acp.SessionNotification {
	c.loadSessionBufMu.Lock()
	buf := c.loadSessionBuf
	c.loadSessionBuf = nil
	c.loadSessionBufMu.Unlock()
	// Replay can span more than one session (the buffer is drained whole), so
	// the merger is keyed per notification session id: one shared stream
	// would let two sessions' identical toolCallIds collide.
	merge := newSessionToolOutputMerger(c.connRef)
	if merge.Apply != nil {
		for i := range buf {
			buf[i].Update = merge.Apply(string(buf[i].SessionId), buf[i].Update)
		}
	}
	return buf
}

// GetLoadSessionBufLen returns the number of notifications currently collected
// in the LoadSession replay buffer, without clearing it. Used by the sync
// handler to detect when the replay has stopped growing (replay completed).
func (c *ClawBenchACPClient) GetLoadSessionBufLen() int {
	c.loadSessionBufMu.Lock()
	defer c.loadSessionBufMu.Unlock()
	return len(c.loadSessionBuf)
}

// ReplayEndSeen reports whether CodeBuddy's explicit "history replay end" marker
// has arrived since the last ResetReplayEnd. It is the authoritative
// end-of-replay signal, letting the load handler stop waiting immediately
// rather than only after a quiet window.
func (c *ClawBenchACPClient) ReplayEndSeen() bool {
	return c.replayEndSeen.Load()
}

// ResetReplayEnd clears the history-replay end marker. Call at the start of a
// LoadSession replay so a marker from a previous replay cannot be mistaken for
// this one's.
func (c *ClawBenchACPClient) ResetReplayEnd() {
	c.replayEndSeen.Store(false)
}

// SetLoadSessionBufForTest injects replay notifications for testing.
// Production code must not use this.
func (c *ClawBenchACPClient) SetLoadSessionBufForTest(buf []acp.SessionNotification) {
	c.loadSessionBufMu.Lock()
	c.loadSessionBuf = buf
	c.loadSessionBufMu.Unlock()
}

// GetCommandsAsInfo returns cached commands as AvailableCommandInfo slices
// for JSON serialization to the frontend.
func (c *ClawBenchACPClient) GetCommandsAsInfo() []AvailableCommandInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	cmds := make([]AvailableCommandInfo, 0, len(c.commands))
	for _, c := range c.commands {
		info := AvailableCommandInfo{
			Name:        c.Name,
			Description: c.Description,
		}
		if c.Input != nil && c.Input.Unstructured != nil {
			info.InputHint = c.Input.Unstructured.Hint
		}
		cmds = append(cmds, info)
	}
	return cmds
}

// SetCommands caches available commands from an ACP session update.
func (c *ClawBenchACPClient) SetCommands(cmds []acp.AvailableCommand) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.commands = cmds
}

// MergeCommandsFromScan merges pre-scanned plugin commands with cached ACP commands.
// ACP commands (from AvailableCommandsUpdate) take precedence. The merge ensures
// plugin commands are available in the client cache even before the ACP agent sends
// its delayed AvailableCommandsUpdate (issue #383).
func (c *ClawBenchACPClient) MergeCommandsFromScan(pluginCmds []AvailableCommandInfo) {
	if len(pluginCmds) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	// Build set of existing command names from ACP (canonical — leading "/"
	// ignored, see canonicalCommandName).
	existing := make(map[string]struct{}, len(c.commands))
	for _, cmd := range c.commands {
		existing[canonicalCommandName(cmd.Name)] = struct{}{}
	}

	// Add plugin commands not already present
	for _, info := range pluginCmds {
		if _, found := existing[canonicalCommandName(info.Name)]; !found {
			c.commands = append(c.commands, acp.AvailableCommand{
				Name:        info.Name,
				Description: info.Description,
			})
			existing[canonicalCommandName(info.Name)] = struct{}{}
		}
	}
}

// touchConnActivity records a notification as connection activity.
//
// Keeps the connection alive for async workflows (e.g. /deep-research): the
// idle sweep must not close a connection that is still receiving events even
// after Prompt returns and the session is unregistered from sessionRoutes.
// This MUST be lock-free (atomic) — it runs on the ACP notification processing
// goroutine, and RPCs like NewSession hold conn.mu while waiting for queued
// notifications to be processed. Taking conn.mu here would deadlock.
//
// Three distinct signals: every notification refreshes connection liveness
// (idle sweep), only model-driven ones refresh the stall watchdog's progress
// clock, and every frame that was actually sent to a stream refreshes the
// adopted turn's activity clock.
//
// Why the third is broader: backgroundTurnActivitySince measures the stream's
// silence, so its rule is "any frame rules". Reading it as "nothing the MODEL
// said" instead is precisely the mistake that let a 17-minute CI wait look idle
// — that stretch was all tool frames. Housekeeping notifications that reach no
// stream (AvailableCommandsUpdate and friends) still refresh liveness only, so
// they cannot mask a hung turn either.
func touchConnActivity(conn *ACPConn, u acp.SessionUpdate, reachesStream bool) {
	if conn == nil {
		return
	}
	conn.TouchSessionUpdate()
	if isModelProgressUpdate(u) {
		conn.TouchModelProgress()
	}
	if reachesStream {
		conn.TouchBackgroundTurnActivity()
	}
}

// SessionUpdate converts ACP session update notifications to StreamEvents.
// Called by the SDK's internal goroutine from Connection.receive().
// It routes the update to the correct StreamEvent channel based on the
// ACP session ID. If no route is registered (session unregistered or
// cancelled), the update is silently dropped.
//
//nolint:gocyclo // 按 sessionUpdate 类型分发（文本 / 工具 / 计划 / 后台任务 / 生命周期），线性 switch 多分支
func (c *ClawBenchACPClient) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	if c.handleBackgroundLifecycle(n) {
		return nil
	}

	// The SDK's SessionUpdate union misclassifies extension variants: its
	// fallback blocks match on field presence, so an unknown discriminator can
	// be parsed into a known struct (e.g. `tool_call_pending` with toolCallId +
	// title becomes ToolCall) with every payload field wrong. The original name
	// survives in the variant's SessionUpdate field, so detect the mismatch and
	// ignore it here — the SDK's unhandled hook handles these (see acp_ext.go).
	// Without this the branch below would emit a bogus tool_use for a frame that
	// is not a tool call at all.
	if sessionUpdateVariantMismatch(n.Update) {
		return nil
	}

	// Cache available commands from the update (before route lookup).
	// Merge with any pre-scanned plugin commands to avoid losing them
	// when the first AvailableCommandsUpdate only contains built-in commands
	// (CodeBuddy plugin race, issue #383). ACP commands take precedence.
	// Also sync the merged result to the registry so mapACPSessionUpdate()
	// reads consistent state when it runs next.
	if n.Update.AvailableCommandsUpdate != nil {
		c.mergeAndSyncCommands(n.Update.AvailableCommandsUpdate.AvailableCommands)
	}

	// During LoadSession replay, collect messages in buffer instead of
	// routing to WS stream channels. The load handler reads them after
	// the LoadSession RPC returns.
	if c.bufferReplayUpdate(n) {
		touchConnActivity(c.connRef, n.Update, false)
		return nil
	}

	// An agent-initiated turn (CodeBuddy background_drain) announces itself on
	// an IDLE session: the user's turn returned long ago, so no route is
	// registered and the lookup below would drop the whole turn. Open a route
	// for it first — see acp_background_turn.go and issue #644.
	if n.Update.SessionInfoUpdate != nil {
		if reqID, isBackgroundTurn := codeBuddyUnsolicitedTurn(PatchMetaAny(n.Update.SessionInfoUpdate.Meta)); isBackgroundTurn {
			c.adoptBackgroundTurn(string(n.SessionId), reqID)
		}
	}

	c.mu.Lock()
	sid := string(n.SessionId)
	ch, ok := c.sessionRoutes[sid]
	deb := c.debouncers[sid]
	work := c.backgroundWork[sid]
	sp := c.pumps[sid]
	if c.detachBackground && sid == c.activeSessionID && c.lifetime.Err() == nil && c.isDetachedSubagentUpdate(n.Update) {
		c.mu.Unlock()
		// Its frames stay out of the reply, but it can still ask for permission,
		// and that card needs the command or file the tool call named.
		c.cacheToolInput(n.SessionId, n.Update)
		if c.connRef != nil {
			c.connRef.TouchSessionUpdate()
		}
		return nil
	}
	if c.detachBackground && c.lifetime.Err() == nil && isBackgroundSubagentLaunch(n.Update) &&
		c.noteSubagentLaunchLocked(sid, string(n.Update.ToolCallUpdate.ToolCallId)) {
		if c.connRef != nil {
			c.connRef.backgroundSubagentStarted.Store(true)
		}
	}
	if sp != nil {
		// A new prompt can end the turn that owns this route before the frame
		// below reaches the pump. The terminal event then waits for the frame.
		sp.pump.beginFrame()
		defer sp.pump.endFrame(deb)
	}
	c.mu.Unlock()
	touchConnActivity(c.connRef, n.Update, true)

	if !ok {
		// No active stream for this session — drop the update.
		// This can happen after a session is cancelled or the prompt completes.
		// The connection activity was already recorded above, so async
		// workflows that continue sending events stay alive.
		return nil
	}

	if !c.attributeOpenCodeChild(string(n.SessionId), &n.Update) {
		return nil
	}

	// Cache tool input from tool_call / tool_call_update frames. Some agents
	// (Cursor) send rawInput on the tool_call but omit it from the later
	// session/request_permission, so RequestPermission reads it back from here
	// to render the approval card's command/file detail. Done after the
	// replay guard so LoadSession replay frames do not populate the cache with
	// historical inputs, and BEFORE the output merger runs (inside
	// mapACPSessionUpdateTo): the merger only rewrites rawOutput, and this
	// cache must hold the raw wire rawInput, keyed by (session, toolCallId)
	// exactly as the permission request will look it up.
	c.cacheToolInput(n.SessionId, n.Update)

	var relay chan<- StreamEvent
	var emit func(StreamEvent)
	if sp != nil {
		relay, emit = sp.relay, sp.pump.push
	}
	if emit == nil {
		// No pump (tests, or a route without one): the original path.
		mapACPSessionUpdate(n.Update, ch, ctx, c.connRef, deb)
	} else {
		mapACPSessionUpdateTo(n.Update, relay, emit, ctx, c.connRef, deb)
	}
	// Signal only after the final frame has been forwarded to the stream.
	if work != nil && work.commands != nil {
		work.commands.observe(n.Update)
	}
	return nil
}

// bufferReplayUpdate records a LoadSession replay frame in the replay buffer
// and reports whether the update was consumed by it.
func (c *ClawBenchACPClient) bufferReplayUpdate(n acp.SessionNotification) bool {
	if !c.IsLoadSessionActive() {
		return false
	}
	// CodeBuddy brackets the replay with historyReplay start/end markers. Record
	// the end marker so the load handler can stop waiting as soon as the replay
	// is genuinely complete (see ReplayEndSeen).
	if n.Update.SessionInfoUpdate != nil {
		replayMeta, _ := n.Update.SessionInfoUpdate.Meta.Value()
		if metaStringOf(replayMeta, metaKeyCodeBuddyHistoryReplay) == "end" {
			c.replayEndSeen.Store(true)
		}
	}
	c.loadSessionBufMu.Lock()
	c.loadSessionBuf = append(c.loadSessionBuf, n)
	c.loadSessionBufMu.Unlock()
	return true
}

// attributeOpenCodeChild folds an OpenCode v2 sub-agent frame under the tool
// call that spawned it (see acp_opencode_children.go). A child frame whose
// parent cannot be resolved yet is dropped — it must never leak into the main
// timeline (issue #639) — and that is what the false return reports.
func (c *ClawBenchACPClient) attributeOpenCodeChild(sessionID string, update *acp.SessionUpdate) bool {
	c.noteOpenCodeSubagentCall(sessionID, *update)
	if !isOpenCodeChildSessionUpdate(*update) {
		return true
	}
	parentID := c.resolveOpenCodeChildParent(*update)
	if parentID == "" {
		return false
	}
	stampParentToolCallID(update, parentID)
	return true
}

// handleBackgroundLifecycle consumes ordered lifecycle notifications before
// the content route lookup, including notifications on an idle session.
func (c *ClawBenchACPClient) handleBackgroundLifecycle(n acp.SessionNotification) bool {
	if u := n.Update.SessionInfoUpdate; u != nil {
		if meta := PatchMetaAny(u.Meta); meta[backgroundEventKey] != nil {
			if !c.IsLoadSessionActive() {
				c.onBackgroundEvent(string(n.SessionId), meta[backgroundEventKey])
			}
			return true
		}
	}
	return c.maybeCloseAdoptedTurn(n)
}

// maybeCloseAdoptedTurn is the LEGACY path for CodeBuddy's non-standard
// `session_end` frame — kept only for SDK releases that re-type unknown
// discriminators into SessionInfoUpdate (v0.13.5 did). Since schema 1.32 the
// union rejects the frame at decode time, so this never fires and the real
// handling lives in the SDK's unhandled hook: dispatchSessionUpdateVariant in
// acp_ext.go, which reads the discriminator from the raw params.
//
// Do NOT rely on this function for the background_drain turn: it is a backstop
// for an SDK downgrade, not the live path.
//
// It reads the variant from the typed struct on the same goroutine that
// delivers the turn's content, which is what would keep the terminal event
// ordered after every frame.
//
// Reports whether the frame closed an adopted turn; a user turn's session_end
// returns false and keeps its existing handling.
func (c *ClawBenchACPClient) maybeCloseAdoptedTurn(n acp.SessionNotification) bool {
	if n.Update.SessionInfoUpdate == nil || n.Update.SessionInfoUpdate.SessionUpdate != sessionEndVariant {
		return false
	}
	return c.closeBackgroundTurnOnSessionEnd(string(n.SessionId))
}

// isModelProgressUpdate reports whether an ACP session update represents
// model-driven output (agent text, thinking, tool activity, or a plan) as
// opposed to housekeeping the agent emits on its own schedule.
//
// The stall watchdog keys off model progress, so this classifier decides
// whether a hung turn is detected. Housekeeping variants — most notably
// AvailableCommandsUpdate, which CodeBuddy re-emits every ~8 minutes on plugin
// registry refresh — keep arriving while the model produces nothing, so
// counting them as progress makes the watchdog blind to exactly the failure it
// exists to catch (a prompt stuck on an upstream empty stream).
//
// Allowlist rather than denylist: a future housekeeping variant is then
// excluded by default instead of silently disarming the watchdog.
func isModelProgressUpdate(update acp.SessionUpdate) bool {
	switch {
	case update.AgentMessageChunk != nil, // model text
		update.AgentThoughtChunk != nil, // model reasoning
		update.ToolCall != nil,          // model requested a tool
		update.ToolCallUpdate != nil,    // tool status/result
		update.Plan != nil,              // model's execution plan
		update.PlanUpdate != nil,
		update.PlanRemoved != nil:
		return true
	default:
		// UserMessageChunk (user/steer echo), AvailableCommandsUpdate,
		// CurrentModeUpdate, ConfigOptionUpdate, SessionInfoUpdate,
		// UsageUpdate — none of these prove the model is still working.
		return false
	}
}

// mergeAndSyncCommands merges incoming ACP commands with pre-scanned plugin
// commands (ACP takes precedence) and syncs the result to the agent capability
// registry so mapACPSessionUpdate reads consistent state.
func (c *ClawBenchACPClient) mergeAndSyncCommands(acpCmds []acp.AvailableCommand) {
	c.mu.Lock()
	if len(c.commands) > 0 {
		// Merge: ACP commands first, then pre-scanned commands not in ACP.
		// Canonical (slash-stripped) names are used for the dedupe key so a
		// slashless ACP skill ("mmx-cli") and our pre-scanned "/mmx-cli" do not
		// both survive (issue: double slash in the input menu).
		acpNames := make(map[string]struct{}, len(acpCmds))
		for _, cmd := range acpCmds {
			acpNames[canonicalCommandName(cmd.Name)] = struct{}{}
		}
		merged := make([]acp.AvailableCommand, 0, len(acpCmds)+len(c.commands))
		merged = append(merged, acpCmds...)
		for _, cmd := range c.commands {
			if _, inACP := acpNames[canonicalCommandName(cmd.Name)]; !inACP {
				merged = append(merged, cmd)
			}
		}
		c.commands = merged
	} else {
		c.commands = acpCmds
	}
	// Copy merged commands before releasing lock (for registry sync below)
	cmdsCopy := make([]acp.AvailableCommand, len(c.commands))
	copy(cmdsCopy, c.commands)
	c.mu.Unlock()

	// Sync merged commands to registry so mapACPSessionUpdate reads
	// consistent state. This prevents client cache and registry from
	// diverging when the first AvailableCommandsUpdate (built-in only)
	// overwrites pre-scanned plugin commands in the registry.
	if c.connRef != nil {
		agentID := c.connRef.AgentID()
		if agentID != "" {
			infos := make([]AvailableCommandInfo, 0, len(cmdsCopy))
			for _, cmd := range cmdsCopy {
				info := AvailableCommandInfo{
					Name:        cmd.Name,
					Description: cmd.Description,
				}
				if cmd.Input != nil && cmd.Input.Unstructured != nil {
					info.InputHint = cmd.Input.Unstructured.Hint
				}
				infos = append(infos, info)
			}
			GetAgentCapabilityRegistry().UpdateCommands(agentID, infos, c.connRef.CapabilityOrigin())
		}
	}
}

// PermissionKey returns the map key for a pending permission request.
// Exported so the handler layer can construct the key from URL parameters.
func PermissionKey(sessionID, toolCallID string) string {
	return sessionID + ":" + toolCallID
}

// maxCachedToolInputBytes bounds how much rawInput is retained per tool call.
// Cursor's permission-relevant inputs are tiny ({command} / {path}), while other
// backends put whole file bodies in a Write tool's rawInput — and those backends
// already send rawInput on the permission request itself, so caching them is
// pure waste. Oversized inputs are simply not cached (the card degrades to the
// tool name for them, which is no worse than the pre-fix behavior).
const maxCachedToolInputBytes = 32 * 1024

// cacheToolInput records the rawInput carried by a tool_call / tool_call_update
// frame so a later session/request_permission for the same tool call can reuse
// it. Cursor sends rawInput on the tool_call but omits it from the permission
// request (the command is only in the request's title), which otherwise leaves
// the approval card with no command/file detail.
//
// Empty rawInput is ignored: agents send _meta-only updates (e.g. toolResponse)
// with rawInput absent, and those must not clobber a value captured earlier.
func (c *ClawBenchACPClient) cacheToolInput(sessionID acp.SessionId, update acp.SessionUpdate) {
	var toolCallID string
	var rawInput any
	switch {
	case update.ToolCall != nil:
		toolCallID = string(update.ToolCall.ToolCallId)
		rawInput = rawJSONValue(update.ToolCall.RawInput)
	case update.ToolCallUpdate != nil:
		toolCallID = string(update.ToolCallUpdate.ToolCallId)
		if raw, ok := update.ToolCallUpdate.RawInput.Value(); ok {
			rawInput = rawJSONValue(raw)
		}
	default:
		return
	}
	if toolCallID == "" || rawInput == nil {
		return
	}
	b, err := json.Marshal(rawInput)
	if err != nil || len(b) == 0 || string(b) == "{}" || len(b) > maxCachedToolInputBytes {
		return
	}
	c.mu.Lock()
	c.toolInputs[PermissionKey(string(sessionID), toolCallID)] = string(b)
	c.mu.Unlock()
}

// cachedToolInput returns the rawInput captured for a tool call, or "" if none.
func (c *ClawBenchACPClient) cachedToolInput(sessionID, toolCallID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.toolInputs[PermissionKey(sessionID, toolCallID)]
}

// firstAllowOptionID returns the option auto-approve should select: the first
// allow_once / allow_always in the order the agent offered them. Both
// auto-approve paths (with and without an active stream) go through this, so
// they can never pick differently. Empty means the request offers no way to
// allow it, and the caller must not approve.
//
// Picking allow_always is not "remember forever" on our side: the agent owns
// that persistence and stops asking once it is granted. Either way this is one
// answer to one request.
func firstAllowOptionID(options []acp.PermissionOption) acp.PermissionOptionId {
	for _, opt := range options {
		if opt.Kind == acp.PermissionOptionKindAllowOnce || opt.Kind == acp.PermissionOptionKindAllowAlways {
			return opt.OptionId
		}
	}
	return ""
}

// optionByKind returns the first option of the given kind.
func optionByKind(options []acp.PermissionOption, kind acp.PermissionOptionKind) acp.PermissionOptionId {
	for _, opt := range options {
		if opt.Kind == kind {
			return opt.OptionId
		}
	}
	return ""
}

// RequestPermission blocks until the user responds to a permission request
// via the HTTP API, or the context is cancelled (session cancelled/disconnected).
// The ACP SDK dispatches inbound requests on dedicated goroutines, so blocking
// here is safe — it won't deadlock the transport.
//
//nolint:gocyclo,gocognit // RequestPermission has many branches (no-options / known-tool / default / cancelled / allowed) that are clearer inline than factored out
func (c *ClawBenchACPClient) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if len(p.Options) == 0 {
		return acp.RequestPermissionResponse{
			Outcome: acp.NewRequestPermissionOutcomeCancelled(),
		}, nil
	}

	toolCallID := string(p.ToolCall.ToolCallId)
	sessionID := string(p.SessionId)

	// Extract tool info for the frontend card
	title, _ := p.ToolCall.Title.Value()
	kind, _ := p.ToolCall.Kind.Value()
	toolName := extractToolName(title, kind, "")
	var toolInput string
	if rawInput, ok := p.ToolCall.RawInput.Value(); ok {
		if b, err := json.Marshal(rawInput); err == nil {
			toolInput = string(b)
		}
	}
	// An empty object is as useless as no rawInput at all (some agents send
	// `rawInput: {}`), so treat it the same and fall through to the cache.
	if toolInput == "{}" {
		toolInput = ""
	}
	// Some agents omit rawInput from session/request_permission even though they
	// sent it on the preceding tool_call (Cursor: it puts the command only in the
	// request's title). Fall back to the value cached from that tool_call so the
	// approval card can still show what the agent wants to run.
	if toolInput == "" {
		toolInput = c.cachedToolInput(sessionID, toolCallID)
	}

	decision := PermissionDefault
	if c.connRef != nil && PermissionHook != nil {
		decision = PermissionHook(ctx, c.connRef.clawbenchSID, string(kind), toolName, toolInput)
	}
	if ctx.Err() != nil || decision == PermissionDeny {
		if ctx.Err() == nil {
			if id := optionByKind(p.Options, acp.PermissionOptionKindRejectOnce); id != "" {
				return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(id)}, nil
			}
		}
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
	}
	// 自动批准：直接选第一个允许选项，不发卡片。这是唯一不需要人和不需要流的
	// 路径，所以放在发卡之前（它什么都不发，也就没有「已结清的记录卡」）。
	if decision == PermissionAllow || (decision == PermissionDefault && c.connRef != nil && c.connRef.IsAutoApprove()) {
		allowOptionID := firstAllowOptionID(p.Options)
		if decision == PermissionAllow {
			// The hook decided on this request only. "Always" would silence the
			// ones it has yet to see, so without a one-time option the user decides.
			allowOptionID = optionByKind(p.Options, acp.PermissionOptionKindAllowOnce)
		}
		if allowOptionID != "" {
			slog.Info(
				"acp: auto-approving permission request",
				"session_id", sessionID,
				"tool_call_id", toolCallID,
				"tool_name", toolName,
				"option_id", string(allowOptionID),
			)
			return acp.RequestPermissionResponse{
				Outcome: acp.NewRequestPermissionOutcomeSelected(allowOptionID),
			}, nil
		}
		// No usable allow option — fall through to the interactive card flow
		slog.Warn(
			"acp: auto-approve mode but no usable allow option, falling back to interactive",
			"session_id", sessionID,
			"tool_call_id", toolCallID,
		)
	}

	// 需确认卡需要一个会话归属：它在那个会话的聊天面板里弹出。连接所属的
	// clawbench 会话在群聊里是隐藏的成员行，所以先映射到用户在看的那个会话。
	if c.connRef == nil || c.connRef.clawbenchSID == "" {
		slog.Warn(
			"acp: permission request with no session, cancelling",
			"session_id", sessionID,
			"tool_call_id", toolCallID,
			"tool_name", toolName,
		)
		return acp.RequestPermissionResponse{
			Outcome: acp.NewRequestPermissionOutcomeCancelled(),
		}, nil
	}
	cardSession := resolveTimelineSession(c.connRef.clawbenchSID)

	// 确认卡数据：标题是工具名，正文说清这条命令/文件是什么；选项原样用 agent
	// 给的（OptionId 是不透明令牌，答回来时对回去）。
	loc := i18n.LocalizerForLocale(model.Language)
	cardTitle := toolName
	if cardTitle == "" {
		cardTitle = i18n.T(loc, "CardPermissionRequestTitle")
	}
	detail := permissionDetailText(toolInput)
	if detail == "" {
		detail = cardTitle
	}
	options := make([]any, 0, len(p.Options)+1)
	hasReject := false
	for _, o := range p.Options {
		opt := map[string]any{"id": string(o.OptionId), "label": o.Name}
		if k := permissionOptionKind(o.Kind); k != "" {
			opt["kind"] = k
		}
		if o.Kind == acp.PermissionOptionKindRejectOnce || o.Kind == acp.PermissionOptionKindRejectAlways {
			hasReject = true
		}
		options = append(options, opt)
	}
	if !hasReject {
		// 没有拒绝项时补一个：卡片必须有「不」的出口，否则用户只能沉默到超时。
		options = append(options, map[string]any{
			"id": "deny", "label": i18n.T(loc, "CardConfirmDeny"), "kind": "reject_once",
		})
	}
	data := map[string]any{"title": cardTitle, "detail": detail, "options": options}
	// The id carries the member as well as the agent's tool call id: a group
	// timeline session holds several members' connections, and tool call ids
	// are only unique inside one agent process (see permissionCardID).
	cardID := permissionCardID(c.connRef.clawbenchSID, toolCallID)
	_, outCh, openErr := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID:      cardSession,
		CardID:         cardID,
		Tag:            "confirm",
		Title:          cardTitle,
		Detail:         detail,
		Data:           data,
		Channel:        cardkit.ChannelWaiter,
		OwnerSessionID: c.connRef.clawbenchSID,
		// The turn on screen did not ask, and its end must not refuse the tool.
		// A request the agent withdraws still closes the card through ctx.
		NoOwner: c.outlivesCurrentRun(sessionID, p),
	})
	if openErr != nil {
		slog.Warn(
			"acp: could not open the permission card, cancelling",
			"session_id", cardSession,
			"card_id", cardID,
			"err", openErr,
		)
		return acp.RequestPermissionResponse{
			Outcome: acp.NewRequestPermissionOutcomeCancelled(),
		}, nil
	}

	slog.Info(
		"acp: permission request waiting on a confirm card",
		"session_id", cardSession,
		"card_id", cardID,
		"tool_name", toolName,
	)

	select {
	case res := <-outCh:
		if res.State == cardreq.StateSettled && len(res.Answers) > 0 && len(res.Answers[0].Selected) == 1 {
			optionID := acp.PermissionOptionId(res.Answers[0].Selected[0])
			// 只认 agent 真的给过的选项：一张对不上的卡（同 id 的旧请求）不是答案。
			for _, o := range p.Options {
				if o.OptionId == optionID {
					return acp.RequestPermissionResponse{
						Outcome: acp.NewRequestPermissionOutcomeSelected(optionID),
					}, nil
				}
			}
		}
		return acp.RequestPermissionResponse{
			Outcome: acp.NewRequestPermissionOutcomeCancelled(),
		}, nil
	case <-ctx.Done():
		cardreq.Default().Cancel(cardSession, cardID)
		return acp.RequestPermissionResponse{
			Outcome: acp.NewRequestPermissionOutcomeCancelled(),
		}, ctx.Err()
	}
}

// isPathAllowed checks that the given path is absolute and under an allowed root.
// This prevents ACP agents from accessing sensitive files outside the workspace
// (e.g., ~/.clawbench/auto-password, /etc/passwd).
func isPathAllowed(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("path must be absolute: %s", path)
	}
	if !platform.IsPathUnderAnyRoot(path, model.RootPaths) {
		return fmt.Errorf("path not under allowed roots: %s", path)
	}
	return nil
}

// resolveAgentPath turns a path supplied by the agent into the absolute path it
// refers to.
//
// ACP declares fs/read_text_file and fs/write_text_file paths as absolute, but
// several agents (Antigravity, Copilot) send project-relative paths for their
// own bookkeeping files — ".gemini/.../crash_*.log", ".copilot/session-state/
// ...lock". Rejecting those aborted the whole turn: the agent answers the
// prompt with a generic "Internal error" instead of end_turn, so the reply was
// already on screen while the UI kept waiting for completion (issue #617).
//
// The agent process is spawned with cmd.Dir = the connection's project
// directory, so a relative path unambiguously means "relative to that
// directory". Resolve against it and let isPathAllowed re-check the result —
// the allowed-roots boundary is unchanged. When no cwd is known (tests, or a
// connection that never spawned) there is nothing to resolve against, so the
// absolute-path requirement still applies.
func (c *ClawBenchACPClient) resolveAgentPath(path string) (string, error) {
	if path != "" && !filepath.IsAbs(path) && c.cwd != "" {
		return filepath.Join(c.cwd, path), nil
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("path must be absolute: %s", path)
	}
	return path, nil
}

// ReadTextFile delegates file reads to the OS filesystem with path validation.
func (c *ClawBenchACPClient) ReadTextFile(_ context.Context, p acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	path, err := c.resolveAgentPath(p.Path)
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	if allowErr := isPathAllowed(path); allowErr != nil {
		return acp.ReadTextFileResponse{}, allowErr
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	content := string(b)
	if p.Line != nil || p.Limit != nil {
		lines := strings.Split(content, "\n")
		start := 0
		if p.Line != nil && *p.Line > 0 {
			start = int(*p.Line - 1)
			if start > len(lines) {
				start = len(lines)
			}
		}
		end := len(lines)
		if p.Limit != nil && *p.Limit > 0 && start+int(*p.Limit) < end {
			end = start + int(*p.Limit)
		}
		content = strings.Join(lines[start:end], "\n")
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

// WriteTextFile delegates file writes to the OS filesystem with path validation.
func (c *ClawBenchACPClient) WriteTextFile(_ context.Context, p acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	path, err := c.resolveAgentPath(p.Path)
	if err != nil {
		return acp.WriteTextFileResponse{}, err
	}
	if allowErr := isPathAllowed(path); allowErr != nil {
		return acp.WriteTextFileResponse{}, allowErr
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return acp.WriteTextFileResponse{}, fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	return acp.WriteTextFileResponse{}, os.WriteFile(path, []byte(p.Content), 0o644)
}
