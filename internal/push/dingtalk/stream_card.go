package dingtalk

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clawbench/internal/push/common"

	"github.com/google/uuid"
)

// Token-level streaming for IM-originated turns.
//
// Qoder's shape, copied: the reply is cut into segments of at most one card's
// budget, each segment gets its own card, and every frame re-sends that whole
// segment (DingTalk requires isFull for a streamed markdown variable). Nothing
// is truncated mid-turn and nothing detours into a Markdown bubble while the
// answer streams — a longer reply opens the next card. The terminal push only
// carries what the card set could not deliver. Any card failure drops
// streaming for the rest of the turn; the turn's notifications must never
// depend on it.
var (
	// streamUpdateInterval throttles streaming frames. Each frame re-sends the
	// whole variable (DingTalk requires isFull for markdown), so the interval
	// bounds API amplification; a var so tests can shrink it. Qoder paces the
	// same loop at 250ms (StreamingReplies updateIntervalMs).
	streamUpdateInterval = 250 * time.Millisecond
)

const (
	// streamSegmentRunes is one card's budget — Qoder's splitDeliveryText(text,
	// 4000). Past it the answer continues in a second card, so the streamed
	// text never has to be clipped or annotated with a preview notice.
	streamSegmentRunes = 4000
	// streamCardKey is the streaming markdown variable name in the AI card
	// template (see docs/spec/features/dingtalk-interactive.md).
	streamCardKey = "content"
	// officialReplyTemplateID is the public AI reply card DingTalk publishes —
	// the one Qoder CN's DingTalk bot uses: plain bubble, bottom-left status
	// line (处理中… / 处理已结束.), no rainbow border and no "内容由AI生成"
	// footer. Its streaming variable is "content" (= streamCardKey) and the
	// status/finish state is carried by the instance-update parameters below.
	officialReplyTemplateID = "675cde2f-f526-40cb-b828-f5b2b57b8b77.schema"
	// streamCardTTL bounds how long an abandoned card state may live (server
	// crash mid-turn, executor exit without Finalize).
	streamCardTTL = 15 * time.Minute
	// streamAPITimeout bounds one create/update round trip.
	streamAPITimeout = 10 * time.Second
	// cardDeliveryTTL bounds how long a finalized card may claim the turn's
	// terminal push (the push arrives seconds after finalize; older claims
	// belong to turns whose push already went out).
	cardDeliveryTTL = 10 * time.Minute
	// streamFinalWait bounds how long StreamFinal blocks waiting for the
	// finalize frame's HTTP round trip. The ledger record lands with that
	// frame, and the terminal push fires the moment Finalize returns —
	// without the wait, a slow frame loses the race and the user gets the
	// full reply twice (card + Markdown bubble).
	streamFinalWait = 6 * time.Second
)

// streamSlot is one card of one turn's answer: the segment of text it carries,
// its instance id, and whether it is still being written to.
type streamSlot struct {
	outTrack string // set once the card instance exists
	created  bool
	text     string // content of the last frame this card accepted
	dead     bool   // this card failed; no later card is attempted either
}

// streamCardState is one session's live streaming cards.
type streamCardState struct {
	target  chatTarget // where the cards are delivered: the asker's DM or the group
	heading string
	started time.Time
	// outcome is the turn's ending, written by StreamFinal before the closing
	// frames run. Zero value = completed.
	outcome common.TurnOutcome
	// done closes once the closing frames are fully handled (delivered or
	// killed); StreamFinal waits on it so the ledger record lands before the
	// turn's terminal push races it.
	done chan struct{}
	// next is the card set armed by a message that arrived while THIS turn was
	// still running (a queued message). It is installed only after this turn's
	// closing pass, so the running turn keeps its card and the next turn gets
	// its own instead of inheriting a finalized one.
	next *streamCardState

	mu        sync.Mutex
	text      strings.Builder
	slots     []*streamSlot
	inFlight  bool
	wantFinal bool // a final frame was requested while one was in flight
	closed    bool // the turn ended; no further deltas are accepted
	dead      bool // finalized or dropped; no further frames
	halted    bool // a card failed: incremental frames stop, closing still runs
	lastSend  time.Time
	// runningSignaled marks the first frame that put readable text on an
	// already-open card. The placeholder's "received" status line flips to
	// "in progress" exactly once; a card created WITH text needs no flip at
	// all, its create payload already says running.
	runningSignaled bool
}

type streamRegistry struct {
	mu        sync.Mutex
	bySession map[string]*streamCardState
	// frames counts the HTTP goroutines (incremental frames and closing passes).
	// Production never waits on it; tests use it to restore their stub URLs
	// only after every goroutine that reads them has finished.
	frames sync.WaitGroup
}

var streamCards = &streamRegistry{bySession: map[string]*streamCardState{}}

func (r *streamRegistry) get(sessionID string) *streamCardState {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.bySession[sessionID]
	if st == nil {
		return nil
	}
	if time.Since(st.started) > streamCardTTL {
		delete(r.bySession, sessionID)
		return nil
	}
	return st
}

// terminal reports whether the state has been finalized or killed, i.e. a new
// card set may replace it.
func (st *streamCardState) terminal() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.dead || st.closed
}

// drop removes the session's state, but only when it is still the same entry:
// WatchStreamCard may already have installed the next turn's state under the
// same key, and the old state's cleanup must not delete that.
func (r *streamRegistry) drop(sessionID string, st *streamCardState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bySession[sessionID] == st {
		delete(r.bySession, sessionID)
	}
}

func (r *streamRegistry) sweepLocked(now time.Time) {
	for sid, st := range r.bySession {
		if now.Sub(st.started) > streamCardTTL {
			st.mu.Lock()
			st.dead = true
			st.mu.Unlock()
			delete(r.bySession, sid)
		}
	}
}

// aiCardTemplateID resolves the template for this turn's streaming card: the
// configured one wins; an unset config falls back to DingTalk's public reply
// card, so the Qoder-style status box works out of the box.
func aiCardTemplateID(m *Manager) string {
	if m == nil {
		return ""
	}
	cfg := m.config()
	if cfg.AiCardTemplateID != "" {
		return cfg.AiCardTemplateID
	}
	return officialReplyTemplateID
}

// replyBlockRunes mirrors the per-block budget of Qoder's official reply card
// (splitInteractionText(content, 5500)): the finished card renders blockList
// as expandable segments, the streaming variable only carries the live draft.
const replyBlockRunes = 5500

// markdownBlocks splits the final reply into the blockList segments the
// official reply card expects.
func markdownBlocks(content string) []map[string]any {
	var blocks []map[string]any
	for _, seg := range splitMarkdown(content, replyBlockRunes) {
		if seg == "" {
			continue
		}
		blocks = append(blocks, map[string]any{"type": 0, "markdown": seg})
	}
	if blocks == nil {
		blocks = []map[string]any{}
	}
	return blocks
}

// replyCardParams renders the official reply card's variable set for one
// content state. The streaming API only ever touches "content"; these ride
// the create payload and the final instance update, where statusLine is the
// bottom-left status text and flowStatus "3" collapses the card to its
// finished container.
//
// The status line tracks the turn's stage, mainline's rule: an empty draft
// says "received, processing", a card that carries text says "in progress",
// and the closing line names the outcome — a stopped or failed turn must not
// read as a finished one.
func replyCardParams(heading, content string, final bool, outcome common.TurnOutcome) map[string]string {
	status := common.T("PushCardStatusProcessing")
	if content != "" {
		status = common.T("PushCardStatusLineRunning")
	}
	flowStatus, copyContent, blocks := "2", "", "[]"
	if final {
		switch outcome {
		case common.TurnInterrupted:
			status = common.T("PushCardStatusLineStopped")
		case common.TurnFailed:
			status = common.T("PushCardStatusLineFailed")
		default:
			status = common.T("PushCardStatusLineDone")
		}
		flowStatus = "3"
		copyContent = content
		if b, err := json.Marshal(markdownBlocks(content)); err == nil {
			blocks = string(b)
		}
	}
	return map[string]string{
		"title":        heading,
		"lastMessage":  heading,
		"content":      content,
		"statusLine":   status,
		"flowStatus":   flowStatus,
		"copy_content": copyContent,
		"blockList":    blocks,
		"hasAction":    "false",
	}
}

// streamEnabled gates the feature: manager up, dingtalk push mode, an
// available card template (config or the official public one), and no client
// actively viewing THIS session in the desktop UI. A tab on another session
// must not stop this turn's card from streaming.
func streamEnabled(m *Manager, sessionID string) bool {
	if aiCardTemplateID(m) == "" {
		return false
	}
	if !IsStarted() || GetPushMode() != "dingtalk" {
		return false
	}
	return !clientOnline(sessionID)
}

// WatchStreamCard arms a streaming card for one IM-originated turn and creates
// it immediately: Qoder's box appears the moment the message is accepted, with
// its status line reading 处理中…, and the answer streams into it afterwards.
// Tool-only stretches therefore stay visible instead of leaving the chat blank
// until the model emits text.
//
// target decides the box's chat: the asker's robot single-chat, or — for a
// group turn — the group's shared space, so the whole group watches one card
// rather than each member getting a private copy.
func WatchStreamCard(sessionID string, target chatTarget, heading string) {
	mgr := GetManager()
	if sessionID == "" || target.userID == "" || !streamEnabled(mgr, sessionID) {
		return
	}
	st := &streamCardState{
		target:  target,
		heading: heading,
		started: time.Now(),
		done:    make(chan struct{}),
	}
	// A message can arrive while the previous turn is still running (it is
	// queued). Replacing the live state would close the running turn's card
	// early and route its remaining deltas into the queued message's card. Hold
	// the new arm until the running turn finalizes; the queued turn starts only
	// after that, so it still gets a card of its own.
	//
	// The session-running check is the recovery path for a stale live state
	// whose executor died without Finalize: once no runner exists, the old
	// state is closed and the new arm takes over immediately. It runs outside
	// the registry lock because it may hit the DB.
	if old := streamCards.get(sessionID); old != nil && !old.terminal() &&
		sessionMessenger != nil && sessionMessenger.IsSessionRunning(sessionID) {
		streamCards.mu.Lock()
		if streamCards.bySession[sessionID] == old && !old.terminal() {
			old.mu.Lock()
			old.next = st
			old.mu.Unlock()
			streamCards.mu.Unlock()
			slog.Info("dingtalk: stream card deferred until the running turn closes",
				"session_id", sessionID, "user_id", target.userID, "conversation_id", target.conversationID)
			return
		}
		streamCards.mu.Unlock()
	}

	streamCards.mu.Lock()
	streamCards.sweepLocked(time.Now())
	old := streamCards.bySession[sessionID]
	streamCards.bySession[sessionID] = st
	streamCards.mu.Unlock()
	// A claim left by an earlier turn must not answer this one: a finalize that
	// landed after its own push (the 6s wait expired) would otherwise be consumed
	// here and send the previous turn's text as the new answer.
	purgeCardDeliveries(sessionID)
	if old != nil {
		// Previous turn's card never finalized (e.g. the executor crashed).
		// Close it out on a best-effort basis.
		old.mu.Lock()
		old.closed = true
		old.mu.Unlock()
		go mgr.pumpStream(sessionID, old, true)
	}
	mgr.pumpStream(sessionID, st, false)
	// Info, not Debug: "the phone got a bubble instead of a card" is answered by
	// whether a card was armed for that turn, and the default log level would
	// otherwise hide it.
	slog.Info("dingtalk: stream card armed",
		"session_id", sessionID, "user_id", target.userID, "conversation_id", target.conversationID)
}

// installNext arms the card a queued message requested while the just-closed
// turn was still running. Called after the old state is dropped and its
// delivery claim recorded, so the next turn starts with a fresh card.
func (m *Manager) installNext(sessionID string, st *streamCardState) {
	st.mu.Lock()
	next := st.next
	st.next = nil
	st.mu.Unlock()
	if next == nil {
		return
	}
	streamCards.mu.Lock()
	if streamCards.bySession[sessionID] != nil {
		// Another arm won the slot (e.g. a fresh message after the old state was
		// already dropped); its card is the right one for the next turn.
		streamCards.mu.Unlock()
		return
	}
	next.started = time.Now()
	streamCards.bySession[sessionID] = next
	streamCards.mu.Unlock()
	m.pumpStream(sessionID, next, false)
	slog.Info("dingtalk: deferred stream card armed", "session_id", sessionID, "user_id", next.target.userID)
}

// StreamDelta feeds one assistant-text delta into the session's card. Cheap
// and non-blocking for the event loop: the HTTP work happens on its own
// goroutine, and frames are throttled. A no-op when no card is armed.
func StreamDelta(sessionID, delta string) {
	if delta == "" {
		return
	}
	st := streamCards.get(sessionID)
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.closed || st.dead {
		st.mu.Unlock()
		return
	}
	st.text.WriteString(delta)
	st.mu.Unlock()
	mgr := GetManager()
	if mgr == nil {
		return
	}
	mgr.pumpStream(sessionID, st, false)
}

// StreamReset discards accumulated deltas after a backend content_reset (the
// failed attempt's text will be re-emitted; keeping it would duplicate).
func StreamReset(sessionID string) {
	st := streamCards.get(sessionID)
	if st == nil {
		return
	}
	st.mu.Lock()
	st.text.Reset()
	st.mu.Unlock()
}

// StreamFinal closes the turn's cards: every card that carries part of the
// answer gets its finalize frame and its finished state. It BLOCKS until that
// work is done (bounded by streamFinalWait) because the caller — the
// executor's Finalize — is immediately followed by the terminal push, which
// consults the delivery ledger recorded here. Without the wait, a slow frame
// loses the race and the user gets the reply twice. Safe to call for sessions
// without an armed card.
//
// outcome decides the card's closing line. A stopped or failed turn says so
// inside the box (Qoder appends the same line to the final text); the note is
// only written when the cards carry the whole reply, because otherwise the
// continuation message is the last thing the user reads and it takes the note
// instead — one turn, one closing line.
func StreamFinal(sessionID string, outcome common.TurnOutcome) {
	st := streamCards.get(sessionID)
	if st == nil {
		return
	}
	mgr := GetManager()
	if mgr == nil {
		streamCards.drop(sessionID, st)
		return
	}
	st.mu.Lock()
	alreadyDead := st.dead
	st.outcome = outcome
	st.mu.Unlock()
	if !alreadyDead {
		mgr.pumpStream(sessionID, st, true)
		if st.done != nil {
			select {
			case <-st.done:
			case <-time.After(streamFinalWait):
				slog.Warn("dingtalk: AI card finalize frame slow, terminal push may duplicate the card",
					"session_id", sessionID)
			}
		}
	}
}

// closeStreamDone releases StreamFinal's wait. Only the finalize frame's
// terminal paths reach it, but the call is defensive so a future kill path
// cannot strand the turn's terminal push behind the full timeout.
func closeStreamDone(st *streamCardState) {
	select {
	case <-st.done:
	default:
		close(st.done)
	}
}

// pumpStream runs one card frame when state and throttle allow, or hands the
// turn to closeStreamCards. final marks the closing pass: it skips the throttle
// and queues itself via wantFinal when a frame is still in flight, so the cards
// can never end mid-stream.
func (m *Manager) pumpStream(sessionID string, st *streamCardState, final bool) {
	st.mu.Lock()
	if st.dead {
		st.mu.Unlock()
		return
	}
	if st.inFlight {
		if final {
			st.wantFinal = true
		}
		st.mu.Unlock()
		return
	}
	if st.closed && !final {
		st.mu.Unlock()
		return
	}
	full := st.text.String()
	if final {
		st.closed = true
		st.wantFinal = false
		if len(st.slots) == 0 || !st.slots[0].created {
			// Never delivered a card (tool-only turn): nothing to finalize.
			st.dead = true
			st.mu.Unlock()
			streamCards.drop(sessionID, st)
			closeStreamDone(st)
			return
		}
		st.inFlight = true
		st.mu.Unlock()
		streamCards.frames.Add(1)
		go m.closeStreamCards(sessionID, st, full)
		return
	}
	if st.halted {
		st.mu.Unlock()
		return
	}
	slot, content, ok := st.planLocked(full)
	if !ok {
		st.mu.Unlock()
		return
	}
	// Content frames are throttled because each one re-renders the whole
	// variable. A card that does not exist yet is created unthrottled, so the
	// box appears the moment the turn starts.
	if slot.created && time.Since(st.lastSend) < streamUpdateInterval {
		st.mu.Unlock()
		return
	}
	st.inFlight = true
	st.mu.Unlock()

	streamCards.frames.Add(1)
	go m.runStreamFrame(sessionID, st, slot, content)
}

// planLocked picks the next card needing a frame: the first whose segment text
// differs from what that card last accepted, creating it when the answer has
// grown past the previous card's budget. One card per tick, like Qoder's
// per-part delivery, so a second card opens after the throttle window rather
// than both firing at once.
func (st *streamCardState) planLocked(full string) (*streamSlot, string, bool) {
	segs := splitStreamSegments(full, streamSegmentRunes)
	for len(st.slots) < len(segs) {
		st.slots = append(st.slots, &streamSlot{})
	}
	if len(st.slots) == 0 {
		st.slots = append(st.slots, &streamSlot{})
	}
	for i, slot := range st.slots {
		if slot.dead {
			continue
		}
		content := ""
		if i < len(segs) {
			content = segs[i].text
		}
		if content == "" && slot.created {
			continue // nothing new (empty draft, or a card a rewind left behind)
		}
		if !slot.created || slot.text != content {
			return slot, content, true
		}
	}
	return nil, "", false
}

// runStreamFrame performs one card's frame: creating the instance when the
// answer opens a new card — the create payload already carries the text — or
// pushing the full segment into the existing one. Failure stops streaming for
// the turn; the closing pass still finishes the cards that landed.
func (m *Manager) runStreamFrame(sessionID string, st *streamCardState, slot *streamSlot, content string) {
	defer streamCards.frames.Done()
	ctx, cancel := context.WithTimeout(context.Background(), streamAPITimeout)
	defer cancel()

	st.mu.Lock()
	target, heading, created, trackID := st.target, st.heading, slot.created, slot.outTrack
	st.mu.Unlock()

	var err error
	if !created {
		trackID = "clawbench-ai-" + uuid.NewString()
		params := replyCardParams(heading, content, false, common.TurnCompleted)
		if content == "" {
			// Arm-time receipt card. Qoder puts the processing notice in the
			// body as a placeholder but never books it as streamed text: its
			// status line stays "received", the first real delta overwrites
			// the body and flips the line to "in progress", and a turn with
			// no real text closes on the finished line instead. Keeping the
			// placeholder out of st.text / slot.text gives us all of that
			// without a second bookkeeping path (and keeps it out of the
			// delivery ledger and the final answer).
			params["content"] = common.T("PushCardStatusProcessing")
			params["statusLine"] = common.T("PushCardStatusProcessing")
		}
		err = m.createAndDeliverTemplate(ctx, aiCardTemplateID(m), target, trackID, params)
	} else {
		err = m.streamUpdate(ctx, trackID, streamCardKey, content, false, false)
	}
	if err != nil {
		slog.Warn("dingtalk: AI card frame failed, streaming dropped", "error", err, "session_id", sessionID)
		m.haltStreaming(sessionID, st, slot)
		return
	}

	st.mu.Lock()
	slot.outTrack, slot.created, slot.text = trackID, true, content
	st.inFlight = false
	st.lastSend = time.Now()
	// The flip is only owed when the card existed BEFORE this frame (a
	// placeholder): a card created with text already carries the running line.
	firstFlip := created && content != "" && !st.runningSignaled
	if firstFlip || (!created && content != "") {
		st.runningSignaled = true
	}
	wantFinal := st.wantFinal || st.closed
	st.mu.Unlock()
	if firstFlip {
		// Best-effort: a lost status flip must not cost the turn its streaming.
		if err := m.updateCardParams(ctx, trackID, map[string]string{
			"statusLine": common.T("PushCardStatusLineRunning"),
		}); err != nil {
			slog.Debug("dingtalk: card running status update failed", "error", err, "session_id", sessionID)
		}
	}
	if wantFinal {
		m.pumpStream(sessionID, st, true)
		return
	}
	m.pumpStream(sessionID, st, false)
}

// haltStreaming stops incremental frames after a card fails. With no card at
// all there is nothing to close, so the state goes away and the terminal push
// carries the whole answer. Once an earlier card landed, the closing pass still
// finishes it and the ledger reports the prefix it holds — and if the turn's
// finalize already arrived while the failed frame was in flight, that pass must
// run NOW: nothing else will, and StreamFinal would sit out its whole timeout
// with the box stuck on 处理中…
func (m *Manager) haltStreaming(sessionID string, st *streamCardState, slot *streamSlot) {
	st.mu.Lock()
	slot.dead = true
	st.halted = true
	st.inFlight = false
	anyCreated := false
	for _, s := range st.slots {
		if s.created {
			anyCreated = true
			break
		}
	}
	closing := anyCreated && (st.closed || st.wantFinal)
	fullText := st.text.String()
	if !anyCreated {
		st.dead = true
		st.wantFinal = false
	}
	if closing {
		st.closed = true
		st.wantFinal = false
		st.inFlight = true
	}
	st.mu.Unlock()
	if anyCreated {
		if closing {
			streamCards.frames.Add(1)
			go m.closeStreamCards(sessionID, st, fullText)
		}
		return
	}
	closeStreamDone(st)
	streamCards.drop(sessionID, st)
	m.installNext(sessionID, st)
}

// closeStreamCards runs the turn's closing pass. Every card that showed
// something gets its finalize frame and its finished state (statusLine +
// flowStatus=3 + blockList) — including cards *after* a failed one, which would
// otherwise stay on 处理中… forever. Each card gets its own timeout so a long
// answer (dozens of cards) cannot run the whole pass past the caller's wait, and
// the pass runs the cards concurrently like Qoder's `Promise.all`.
//
// Coverage is the longest unbroken run of closed cards: the terminal push
// continues exactly where they stop.
func (m *Manager) closeStreamCards(sessionID string, st *streamCardState, fullText string) {
	defer streamCards.frames.Done()
	type plan struct {
		slot   *streamSlot
		text   string
		end    int  // exclusive rune offset this card covers (valid when counts)
		counts bool // part of the answer, not a card a rewind left behind
	}

	st.mu.Lock()
	target, heading, outcome := st.target, st.heading, st.outcome
	segs := splitStreamSegments(fullText, streamSegmentRunes)
	for len(st.slots) < len(segs) {
		st.slots = append(st.slots, &streamSlot{})
	}
	plans := make([]plan, 0, len(st.slots))
	for i, slot := range st.slots {
		if i >= len(segs) && !slot.created {
			break // nothing beyond the answer and no card behind it
		}
		p := plan{slot: slot}
		if i < len(segs) {
			// Always finalize with the authoritative segment text, even for a
			// card whose incremental frame failed: the finalize frame is a
			// separate attempt, and only a card that ACCEPTS it counts toward
			// coverage. Using the last accepted text here (the old rule) broke
			// after a content_reset, when that text is no longer a prefix of
			// the segment and the rune arithmetic over-claimed coverage.
			p.text, p.end, p.counts = segs[i].text, segs[i].end, true
		} else {
			// A card a rewind left behind: close it, but count nothing.
			p.text = slot.text
		}
		plans = append(plans, p)
	}
	st.dead = true
	st.inFlight = false
	st.mu.Unlock()
	streamCards.drop(sessionID, st)

	// Pass 1: give every planned card its closing frame (create it first when a
	// segment never made it to the screen until now).
	closed := make([]bool, len(plans))
	var wg sync.WaitGroup
	for i := range plans {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := plans[i]
			ctx, cancel := context.WithTimeout(context.Background(), streamAPITimeout)
			defer cancel()
			if !p.slot.created {
				p.slot.outTrack = "clawbench-ai-" + uuid.NewString()
				if err := m.createAndDeliverTemplate(ctx, aiCardTemplateID(m), target, p.slot.outTrack,
					replyCardParams(heading, p.text, false, outcome)); err != nil {
					slog.Warn("dingtalk: AI card create failed while closing the turn", "error", err, "session_id", sessionID)
					return
				}
				p.slot.created = true
			}
			// isError is reserved for a turn that failed; a stopped one still
			// ends cleanly and is signalled by its status line instead, so the
			// card does not render as an error when the user simply stopped it.
			if err := m.streamUpdate(ctx, p.slot.outTrack, streamCardKey, p.text, true, outcome == common.TurnFailed); err != nil {
				slog.Warn("dingtalk: AI card finalize frame failed", "error", err, "session_id", sessionID)
				return
			}
			p.slot.text = p.text
			closed[i] = true
		}(i)
	}
	wg.Wait()

	covered := 0
	for i, p := range plans {
		if !closed[i] {
			break
		}
		if p.counts {
			covered = p.end
		}
	}

	// Pass 2: the finished-state instance update, same concurrency rules. The
	// closing line goes on the last card of the answer, and only while the cards
	// carry the whole reply — otherwise the continuation message is what the user
	// reads last and PushSessionEvent notes the outcome there instead.
	fullyCovered := fullText != "" && covered >= runeLen(fullText)
	var wg2 sync.WaitGroup
	for i := range plans {
		if !closed[i] {
			continue
		}
		text := plans[i].text
		if i == len(plans)-1 {
			switch {
			case strings.TrimSpace(fullText) == "" && outcome == common.TurnCompleted:
				// Nothing ever streamed into the box. Qoder closes it with its
				// finished line rather than leaving an empty card.
				text = common.T("PushCardStatusFinished")
			case fullyCovered:
				text = common.WithTurnOutcomeNote(text, outcome)
			}
		}
		card := plans[i].slot
		wg2.Add(1)
		go func(card *streamSlot, body string) {
			defer wg2.Done()
			ctx, cancel := context.WithTimeout(context.Background(), streamAPITimeout)
			defer cancel()
			if err := m.updateCardParams(ctx, card.outTrack, replyCardParams(heading, body, true, outcome)); err != nil {
				slog.Debug("dingtalk: AI card final update failed", "error", err, "session_id", sessionID)
			}
		}(card, text)
	}
	wg2.Wait()

	// An empty card carries nothing, so it must not claim the terminal push: a
	// backend that only emits its answer at finalize would otherwise leave the
	// user with a blank box and no reply.
	if covered > 0 {
		recordCardDelivery(sessionID, target.userID, fullText, covered)
	}
	// The old card set is closed and its claim recorded; a queued message's
	// deferred arm can now take the slot without stealing this turn's card.
	m.installNext(sessionID, st)
	closeStreamDone(st)
	slog.Debug("dingtalk: AI cards finalized", "session_id", sessionID,
		"cards", len(plans), "covered_runes", covered)
}

// streamSegment is one card's slice of the answer. end is the exclusive rune
// offset in the source text, so delivery coverage stays exact even though the
// cut drops the blank lines a segment would otherwise start with.
type streamSegment struct {
	text string
	end  int
}

// splitStreamSegments cuts an answer into per-card segments the way Qoder's
// splitDeliveryText does: at most maxRunes per card, broken at the last newline
// inside the window (never before 60% of it), with the newlines after the break
// dropped. A segment's cut depends only on the text before it, so a growing
// answer keeps the cards the user already watched.
func splitStreamSegments(text string, maxRunes int) []streamSegment {
	runes := []rune(text)
	if len(runes) == 0 {
		return nil
	}
	if len(runes) <= maxRunes {
		return []streamSegment{{text: text, end: len(runes)}}
	}
	var segs []streamSegment
	pos := 0
	for len(runes)-pos > maxRunes {
		cut := maxRunes
		for i := maxRunes; i >= 0; i-- {
			if runes[pos+i] == '\n' {
				cut = i
				break
			}
		}
		if cut < maxRunes*6/10 {
			cut = maxRunes
		}
		start, end := pos, pos+cut
		pos = end
		for pos < len(runes) && runes[pos] == '\n' {
			pos++
		}
		segs = append(segs, streamSegment{text: string(runes[start:end]), end: pos})
	}
	if pos < len(runes) {
		segs = append(segs, streamSegment{text: string(runes[pos:]), end: len(runes)})
	}
	return segs
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// cardDelivery is one finalized card set's claim on the turn's terminal push:
// the cards carried the first deliveredRunes runes of fullText, so the push
// must not repeat them (it sends only the remainder, or nothing).
type cardDelivery struct {
	fullText       string
	deliveredRunes int
	at             time.Time
}

var cardDeliveries sync.Map // sessionID+"\x00"+userID -> *cardDelivery

func deliveryKey(sessionID, userID string) string {
	return sessionID + "\x00" + userID
}

// purgeCardDeliveries drops every claim recorded for a session, whoever asked.
// Called when a new turn arms its cards, so stale claims from an earlier turn
// can never be read as coverage for this one.
func purgeCardDeliveries(sessionID string) {
	if sessionID == "" {
		return
	}
	prefix := sessionID + "\x00"
	cardDeliveries.Range(func(key, _ any) bool {
		if k, ok := key.(string); ok && strings.HasPrefix(k, prefix) {
			cardDeliveries.Delete(key)
		}
		return true
	})
}

func recordCardDelivery(sessionID, userID, fullText string, deliveredRunes int) {
	if sessionID == "" || userID == "" {
		return
	}
	cardDeliveries.Store(deliveryKey(sessionID, userID), &cardDelivery{
		fullText:       fullText,
		deliveredRunes: deliveredRunes,
		at:             time.Now(),
	})
}

// takeCardDelivery consumes the claim for one subscriber's terminal push.
// Once consumed (or expired) the next turn's push behaves normally.
func takeCardDelivery(sessionID, userID string) (*cardDelivery, bool) {
	v, ok := cardDeliveries.LoadAndDelete(deliveryKey(sessionID, userID))
	if !ok {
		return nil, false
	}
	d, _ := v.(*cardDelivery)
	if d == nil || time.Since(d.at) > cardDeliveryTTL {
		return nil, false
	}
	return d, true
}
