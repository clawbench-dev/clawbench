package ai

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// acp_background_turn.go adopts a turn the AGENT starts on its own.
//
// A background task (run_in_background Bash, a detached sub-agent) finishes long
// after the user's turn returned. CodeBuddy then opens a NEW turn on the idle
// session: it first announces it with
//
//	session_info_update._meta["codebuddy.ai/unsolicitedTurn"] = {requestId, reason:"background_drain"}
//
// and streams that turn's content immediately afterwards (see
// docs/dev/codebuddy_acp_extensions.md §5, "非用户发起的 drain 轮").
//
// The host must open a turn for it. Without one, every frame of that turn hits
// the "no route for this session" drop in SessionUpdate — the session then goes
// silent forever, which is exactly issue #644: the agent says "I'll wake you up
// when it's done" and nothing ever appears afterwards.
//
// This file only ADOPTS the turn: it registers a stream route and hands the
// channel to the service layer, which owns persistence and the UI. Content
// interpretation is unchanged — the adopted frames go through the normal
// mapping, so tool calls, thinking and usage all behave as in a user turn.

const (
	// metaKeyCodeBuddyUnsolicitedTurn is the CodeBuddy _meta key announcing a
	// turn the agent started by itself.
	metaKeyCodeBuddyUnsolicitedTurn = "codebuddy.ai/unsolicitedTurn"
	// backgroundTurnReasonDrain is the only reason this host adopts. A future
	// reason would need its own policy (and its own consumer), so it is not
	// silently treated as a drain.
	backgroundTurnReasonDrain = "background_drain"
	// sessionEndVariant is CodeBuddy's non-standard "this turn is over" frame.
	// It is read from the RAW params in the SDK's unhandled hook
	// (dispatchSessionUpdateVariant in acp_ext.go), NOT from the typed struct:
	// since schema 1.32 the union rejects a foreign discriminator at decode time
	// (v0.13.5 re-typed it as SessionInfoUpdate). Reading it off the typed path
	// is why issue #644 regressed — an adopted turn never saw its terminal.
	sessionEndVariant = "session_end"
)

// backgroundTurn is one adopted agent-initiated turn.
type backgroundTurn struct {
	// ch is the stream channel the turn's frames are delivered on. It is never
	// closed by this package: the raw notification pump and the SDK's typed
	// callback run on different goroutines, so a close here could race a send
	// and panic. The consumer stops reading and the route is dropped instead.
	ch chan StreamEvent
	// route is the same channel as the send-only view stored in sessionRoutes.
	// Kept so route ownership can be compared without a type conversion.
	route chan<- StreamEvent
	// pump preserves frame order while the service waits for its run claim.
	pump *eventPump
	// ctx ends the handoff when this route is abandoned, or when the connection
	// closes while the agent is still sending the turn.
	ctx context.Context
	// abandon cancels ctx, which also stops the pump.
	abandon context.CancelFunc
	// outliveConn unties ctx from the connection once the turn has all its frames.
	outliveConn func() bool
	// previous is closed once the turn adopted before this one is fully consumed
	// (nil when there is none), so back-to-back reports persist in order.
	previous <-chan struct{}
	// consumed is closed when this turn's consumer is finished with it.
	consumed chan struct{}
	// subagents are the background subagents this turn started.
	subagents map[string]struct{}
	// cancelSent is reserved under the client lock before writing session/cancel.
	cancelSent bool
	// requestID is the CLI-assigned id of the turn (from the announcement).
	requestID string
	// stopStallWatchdog releases the no-progress watchdog armed for this turn.
	// Idempotent; nil before the watchdog is armed (e.g. a consumer-registered
	// adoption that failed).
	stopStallWatchdog func()
	// started is when the turn was adopted. It is the fallback origin for the
	// turn's backstop (BackgroundTurnBackstop), used only until the turn
	// produces its first frame.
	started time.Time
}

// CancelAdoptedBackgroundTurn stops the turn that owns events, if it still has
// the route. The service invokes it only for an explicit user stop. It reports
// whether the turn was still running in the agent, and is therefore stopping.
func CancelAdoptedBackgroundTurn(sessionID string, events <-chan StreamEvent) bool {
	conn := GetACPConnManager().GetConn(sessionID)
	return conn != nil && conn.cancelAdoptedBackgroundTurn(events)
}

func (c *ACPConn) cancelAdoptedBackgroundTurn(events <-chan StreamEvent) bool {
	c.mu.Lock()
	client, conn, sid := c.client, c.conn, c.acpSID
	c.mu.Unlock()
	if client == nil || conn == nil {
		return false
	}
	client.mu.Lock()
	box := client.backgroundTurns[sid]
	if box == nil || client.lifetime.Err() != nil {
		client.mu.Unlock()
		return false
	}
	turn := box.Turn()
	if turn.ch != events || client.sessionRoutes[sid] != turn.route {
		client.mu.Unlock()
		return false
	}
	if turn.cancelSent || client.backgroundCancelDone != nil {
		client.mu.Unlock()
		return turn.cancelSent
	}
	// Reserve the write before releasing the route to a new prompt.
	turn.cancelSent = true
	done := make(chan struct{})
	client.backgroundCancelDone = done
	client.mu.Unlock()
	go func() {
		sendBackgroundTurnCancel(client.lifetime, conn, sid)
		client.mu.Lock()
		client.backgroundCancelDone = nil
		close(done)
		client.mu.Unlock()
	}()
	return true
}

func sendBackgroundTurnCancel(lifetime context.Context, conn *acp.ClientSideConnection, sid string) {
	if err := conn.Cancel(lifetime, acp.CancelNotification{SessionId: acp.SessionId(sid)}); err != nil {
		slog.Debug("acp: background turn cancel failed", "acp_sid", sid, "error", err)
	}
}

// stopWatchdog releases this turn's watchdog if one was armed. Safe on a turn
// that never armed one.
func (t *backgroundTurn) stopWatchdog() {
	if t != nil && t.stopStallWatchdog != nil {
		t.stopStallWatchdog()
	}
}

// codeBuddyUnsolicitedTurn reports the requestId of an agent-initiated turn
// announcement. ok is false for any other _meta shape, including a plain
// session_info_update (title/updatedAt) and a turn announced for a reason this
// host does not handle.
func codeBuddyUnsolicitedTurn(meta map[string]any) (requestID string, ok bool) {
	if len(meta) == 0 {
		return "", false
	}
	raw, present := meta[metaKeyCodeBuddyUnsolicitedTurn]
	if !present {
		return "", false
	}
	payload, isMap := raw.(map[string]any)
	if !isMap {
		return "", false
	}
	if metaString(payload["reason"]) != backgroundTurnReasonDrain {
		return "", false
	}
	id := strings.TrimSpace(metaString(payload["requestId"]))
	if id == "" {
		return "", false
	}
	return id, true
}

// adoptBackgroundTurn opens a stream route for an agent-initiated turn and hands
// it to the service layer. Called from SessionUpdate (the SDK notification
// goroutine) BEFORE the route lookup, which would otherwise drop the whole turn.
//
// It must not block: registering the route is a map write under the client's
// leaf lock, and the consumer is started on its own goroutine.
func (c *ClawBenchACPClient) adoptBackgroundTurn(acpSessionID, requestID string) {
	conn := c.connRef
	if conn == nil {
		return
	}
	handler := backgroundTurnHandler()
	if handler == nil {
		// No consumer is wired (tests, or a build that does not run the service
		// layer). Registering a route anyway would only fill a channel nobody
		// reads, so leave the frames on the existing drop path.
		slog.Debug("acp: agent-initiated turn with no consumer",
			"acp_sid", acpSessionID, "request_id", requestID)
		return
	}

	turn, ok := c.beginBackgroundTurn(acpSessionID, requestID)
	if !ok {
		return
	}
	// CodeBuddy reuses the previous turn's requestId for this turn, so the
	// replay filter would otherwise drop the whole reply as "stale". Whitelist
	// the id for as long as the turn is being consumed.
	conn.noteAdoptedTurnRequestID(requestID)

	sid := conn.clawbenchSID
	slog.Info("acp: adopting agent-initiated turn",
		"clawbench_sid", sid,
		"acp_sid", acpSessionID,
		"request_id", requestID)

	// Arm the same no-progress watchdog a user turn gets.
	//
	// An adopted turn is announced and then streamed with no Prompt() call in
	// flight, so nothing else bounds it: without this an agent that announces a
	// background drain and then goes quiet leaves the turn open until the
	// service layer's backstop (no frames at all for backgroundTurnQuietTimeout)
	// closes it.
	//
	// The judge is unchanged (isStalled): model progress, an in-flight tool and
	// a pending elicitation all suppress it, so a long build or a permission
	// prompt inside a background turn is still protected. Only the timing source
	// is new — reset here, so a stale timestamp from the previous turn cannot
	// fire immediately.
	//
	// That suppression is exactly why this watchdog is not enough on its own: a
	// turn sitting inside one tool call (a CI wait) is never "stalled" by this
	// judge. The service-layer backstop covers that shape by measuring silence
	// in the stream instead. The two are deliberate complements, not duplicates.
	conn.TouchModelProgress()
	// A detached subagent's unfinished tool must not suppress it either: its
	// closing frame is filtered out, so nothing else would clear the flag.
	conn.SetToolInFlight(false)
	stopWatchdog := conn.startStallWatchdog(context.Background(), func() {
		c.terminateStalledBackgroundTurn(acpSessionID, turn)
	})
	// Publish the stop handle under the same lock RegisterSession reads it with.
	// A user turn can take the session over while this watchdog is being armed;
	// an unsynchronised write here raced that read. If the takeover already
	// happened, the turn is no longer registered — release the watchdog now
	// rather than leaving it to fire against a route that is gone.
	c.mu.Lock()
	if box, registered := c.backgroundTurns[acpSessionID]; registered && box.Turn() == turn {
		turn.stopStallWatchdog = stopWatchdog
	} else {
		stopWatchdog()
	}
	// Start this turn's activity clock.
	//
	// The activity this turn produces (model output, tool calls, a permission
	// prompt awaiting the user) is a HEARTBEAT, not a substitute for the
	// no-progress judgement: the watchdog runs the same isStalled check a user
	// turn gets, so a turn that announces and then goes silent is still closed.
	// What it no longer does is measure the turn's age — see
	// ACPConn.TouchBackgroundTurnActivity.
	conn.TouchBackgroundTurnActivity()
	c.mu.Unlock()

	// end is idempotent: the consumer calls it when it finishes, and the
	// deferred call covers an early return (or a panic) inside it.
	var once sync.Once
	end := func() {
		once.Do(func() { c.releaseBackgroundRoute(acpSessionID, turn) })
	}
	go func() {
		defer end()
		if turn.previous != nil {
			<-turn.previous
		}
		var waitCtx context.Context
		if c.detachBackground {
			waitCtx = turn.ctx
		}
		handler(waitCtx, sid, turn.ch, end)
	}()
}

// BackgroundTurnBackstop reports how far past its quiet window an adopted turn
// has gone without a single frame: negative while it is still alive, otherwise
// how overdue it is.
//
// The service layer's consumer polls this with its own quiet window and ends the
// turn when the answer is >= 0. What it replaces is a flat cap on the turn's whole
// duration, which killed exactly the healthy long runs: a CodeBuddy background
// drain waiting on a CI pipeline spent 17 minutes inside one tool call and was
// cut at the 30-minute mark while it was working perfectly.
//
// Measuring silence rather than age is the point:
//   - a CI wait, a long build, an agent that keeps talking: frames keep coming,
//     so it never fires;
//   - a turn that dies mid-tool (the shape the stall watchdog deliberately
//     cannot see, because a tool in flight always suppresses it): silent, so it
//     fires;
//   - backgroundTaskQuiet: the agent running a task in the background gets a
//     longer silence allowance, because its silence there is expected and the
//     result arrives as an unsolicited turn when the task finishes.
//
// Sessions with no adopted turn return a large negative value, so a caller that
// runs on a user turn's stream (a group member has no adoption of its own) is
// never capped by this.
func BackgroundTurnBackstop(sessionID string, quiet, backgroundTaskQuiet time.Duration) time.Duration {
	if quiet <= 0 {
		return -time.Duration(1<<62 - 1)
	}
	conn := GetACPConnManager().GetConn(sessionID)
	if conn == nil {
		return -time.Duration(1<<62 - 1)
	}
	start, ok := conn.adoptedTurnStarted()
	if !ok {
		return -time.Duration(1<<62 - 1)
	}
	// Note the ORDER: the window is chosen by the CURRENT background-task state,
	// and the activity clock never writes that state. Reading the clock first
	// and the state afterwards would let a concurrent update flip the flag
	// between them and answer the opposite question ("is the task running?" when
	// the clock was measured for "is it silent?"), which is not a rule anyone
	// wrote.
	if backgroundTaskQuiet > quiet && conn.backgroundTasksRunning.Load() {
		quiet = backgroundTaskQuiet
	}
	return conn.backgroundTurnActivitySince(start, quiet)
}

// adoptedTurnStarted reports when this session's adopted turn began.
//
// It reads the boxed turns through backgroundTurnsSnapshot rather than taking
// the client lock, so the backstop's periodic call cannot block the SDK's
// notification goroutine (which holds that lock while routing frames). Per-box
// leaf locks are the same pattern the rest of the adoption code uses.
func (c *ACPConn) adoptedTurnStarted() (time.Time, bool) {
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client == nil {
		return time.Time{}, false
	}
	for _, box := range client.backgroundTurnsSnapshot() {
		if started, ok := box.started(); ok {
			return started, true
		}
	}
	return time.Time{}, false
}

// terminateStalledBackgroundTurn closes an adopted turn whose agent stopped
// producing anything.
//
// It delivers the turn's terminal event instead of killing the agent process.
// A user turn kills on stall because its own Prompt RPC would otherwise hang
// forever; an adopted turn has no RPC to unblock, and the agent process is
// shared with the user's session — killing it would take down a working
// conversation to finish a bubble.
func (c *ClawBenchACPClient) terminateStalledBackgroundTurn(acpSessionID string, turn *backgroundTurn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if box := c.backgroundTurns[acpSessionID]; box == nil || box.Turn() != turn {
		return
	}
	// The terminal needs a reason, or the service layer records this as a
	// normal completion and the user is left with a reply that stops mid-word
	// and no explanation. ReasonStalled is the honest label: the turn did not
	// end, it was ended — and unlike ReasonTimeout it stays retryable, because
	// the turn budget was never spent.
	c.endBackgroundTurnLocked(acpSessionID, turn, StreamEvent{Type: "done", Reason: ReasonStalled})
}

// endBackgroundTurnLocked queues the turn's terminal event and gives up its
// route. The consumer still drains the pump at its own pace, but the agent may
// start its next turn at once (two background tasks finishing together), and
// that one needs a route of its own: frames sent here would land behind the
// terminal event and be lost. Called with c.mu held.
func (c *ClawBenchACPClient) endBackgroundTurnLocked(acpSessionID string, turn *backgroundTurn, terminal StreamEvent) bool {
	// A user turn may have replaced the route (RegisterSession) while this turn
	// was still being consumed; that other turn must not be ended.
	if c.sessionRoutes[acpSessionID] != turn.route {
		return false
	}
	delete(c.backgroundTurns, acpSessionID)
	if c.connRef != nil {
		c.connRef.clearAdoptedTurnRequestID(turn.requestID)
	}
	c.removeBackgroundRouteLocked(acpSessionID, turn)
	turn.pump.finish(terminal)
	turn.outliveConn()
	return true
}

// removeBackgroundRouteLocked flushes buffered tool frames into the pump and
// drops the route. Called with c.mu held, by the turn that owns the route.
func (c *ClawBenchACPClient) removeBackgroundRouteLocked(acpSessionID string, turn *backgroundTurn) {
	c.detachSubagentsLocked(turn.subagents)
	if deb, ok := c.debouncers[acpSessionID]; ok {
		deb.flushAll()
		if deb.mergeOutput.StartTurn != nil {
			deb.mergeOutput.StartTurn(acpSessionID)
		}
		delete(c.debouncers, acpSessionID)
	}
	delete(c.sessionRoutes, acpSessionID)
	delete(c.pumps, acpSessionID)
}

// beginBackgroundTurn registers the route for an adopted turn. Returns false
// when a route already exists: a user turn owns the session (the agent's premise
// is that the session is idle), so its frames belong to that turn and must not
// be stolen — the service consumer bails out in that case and the frames keep
// flowing to the live turn.
func (c *ClawBenchACPClient) beginBackgroundTurn(acpSessionID, requestID string) (*backgroundTurn, bool) {
	ch := make(chan StreamEvent, streamChanSize)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.historySyncReserved || c.lifetime.Err() != nil {
		return nil, false
	}
	if _, exists := c.sessionRoutes[acpSessionID]; exists {
		slog.Info("acp: agent-initiated turn ignored, session already streaming",
			"acp_sid", acpSessionID, "request_id", requestID)
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	pump := c.installPumpLocked(acpSessionID, ch, ctx.Done(), cancel)
	turn := &backgroundTurn{
		ch: ch, route: ch, pump: pump, ctx: ctx, abandon: cancel,
		outliveConn: context.AfterFunc(c.lifetime, cancel),
		previous:    c.backgroundTurnTail,
		consumed:    make(chan struct{}),
		requestID:   requestID, started: time.Now(),
	}
	c.backgroundTurnTail = turn.consumed
	c.sessionRoutes[acpSessionID] = ch
	if c.backgroundTurns == nil {
		c.backgroundTurns = make(map[string]*adoptedTurnBox)
	}
	c.backgroundTurns[acpSessionID] = &adoptedTurnBox{box: [1]*backgroundTurn{turn}}
	if prev, hasPrev := c.debouncers[acpSessionID]; hasPrev && prev.mergeOutput.StartTurn != nil {
		prev.mergeOutput.StartTurn(acpSessionID)
	}
	c.debouncers[acpSessionID] = newToolCallDebouncerWithSinkForSession(acpSessionID, ch, pump.push, c.connRef)
	// Mirror RegisterSession: a tool_call always precedes its permission
	// request within the same turn, so entries from an earlier turn are dead
	// weight on a long-lived connection.
	c.resetToolInputsLocked(acpSessionID)
	return turn, true
}

// releaseBackgroundRoute runs when the consumer is finished with the turn.
//
// The route is only removed when it is still the one this turn installed: the
// turn normally gave it up when it ended, and a user turn or the agent's next
// turn may own it now. The registry entry is cleared either way.
func (c *ClawBenchACPClient) releaseBackgroundRoute(acpSessionID string, turn *backgroundTurn) {
	// Stop the watchdog first: it delivers its own terminal, and one arriving
	// after the consumer finished would land on a released route.
	turn.stopWatchdog()
	c.mu.Lock()
	defer c.mu.Unlock()
	if box, ok := c.backgroundTurns[acpSessionID]; ok && box.Turn() == turn {
		delete(c.backgroundTurns, acpSessionID)
	}
	if c.sessionRoutes[acpSessionID] == turn.route {
		if c.connRef != nil {
			c.connRef.clearAdoptedTurnRequestID(turn.requestID)
		}
		c.removeBackgroundRouteLocked(acpSessionID, turn)
	}
	turn.outliveConn()
	turn.abandon()
	close(turn.consumed)
	if c.backgroundTurnTail == turn.consumed {
		c.backgroundTurnTail = nil
	}
}

// backgroundTurnsSnapshot copies the per-session turn boxes so the caller can
// read their leaf locks without holding c.mu.
func (c *ClawBenchACPClient) backgroundTurnsSnapshot() []*adoptedTurnBox {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*adoptedTurnBox, 0, len(c.backgroundTurns))
	for _, box := range c.backgroundTurns {
		out = append(out, box)
	}
	return out
}

// adoptedTurnBox boxes one adopted turn.
//
// It exists so the backstop (which polls from its own goroutine) can read the
// turn's start time under a leaf lock instead of c.mu — taking c.mu on a timer
// would block the SDK's notification goroutine, which holds that lock while
// routing frames.
//
// Only readers OUTSIDE c.mu (the backstop, via started) take the box's lock;
// code that already holds c.mu goes straight to the turn through Turn(), which
// is a plain field read.
type adoptedTurnBox struct {
	mu  sync.Mutex
	box [1]*backgroundTurn
}

// Turn returns the boxed turn. The pointer is immutable once constructed (the
// adopt path only runs before it is published), so it needs no lock; the box is
// still used as the stable identity compared elsewhere.
func (b *adoptedTurnBox) Turn() *backgroundTurn {
	return b.box[0]
}

// started reports when the boxed adopted turn began, or false when the session
// has no adoption in flight.
func (b *adoptedTurnBox) started() (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.box[0] == nil || b.box[0].started.IsZero() {
		return time.Time{}, false
	}
	return b.box[0].started, true
}

// closeBackgroundTurnOnSessionEnd delivers the terminal event to an adopted turn
// when the agent reports that it finished. Returns false when this session's
// route no longer belongs to an adopted turn — an ordinary user turn's
// session_end, or one whose route a user turn has since taken over.
//
// It runs on the SDK's notification goroutine, which is what makes the terminal
// ORDERED after the turn's content: the raw stdout tee runs on a different
// goroutine and would overtake frames still queued in the SDK, truncating the
// reply.
func (c *ClawBenchACPClient) closeBackgroundTurnOnSessionEnd(acpSessionID string) bool {
	return c.finishBackgroundTurn(acpSessionID, "", "completed", "")
}

func (c *ClawBenchACPClient) finishBackgroundTurn(acpSessionID, requestID, state, summary string) bool {
	terminal := StreamEvent{Type: "done"}
	switch state {
	case "failed":
		terminal = StreamEvent{Type: "error", Error: "Background turn failed. " + summary}
	case "stopped":
		// The executor ends a stream on done or error only. A stop the user
		// asked for has already cancelled the consumer; this one says why the
		// reply is short when the agent stopped the turn by itself. Its own
		// reason keeps that apart from a watchdog stall and a host cancel.
		terminal.Reason = ReasonBackgroundStopped
	}
	c.mu.Lock()
	box := c.backgroundTurns[acpSessionID]
	if box == nil || (requestID != "" && requestID != box.Turn().requestID) {
		c.mu.Unlock()
		return false
	}
	turn := box.Turn()
	ended := c.endBackgroundTurnLocked(acpSessionID, turn, terminal)
	c.mu.Unlock()
	if ended {
		// The turn ended on its own, so the watchdog has nothing left to judge.
		turn.stopWatchdog()
	}
	return ended
}
