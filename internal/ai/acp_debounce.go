package ai

import (
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// toolCallDebouncer batches rapid ToolCallUpdate events for the same tool ID
// to reduce the number of WS events sent to the frontend. ACP agents emit
// ToolCallUpdate deltas every ~30ms during tool input streaming, but the
// frontend only needs the final accumulated input for rendering.
//
// Batching strategy:
//   - On the first ToolCallUpdate for a tool ID, start a 50ms timer.
//   - Subsequent updates for the same tool ID are merged (input/output overwritten).
//   - When the timer fires, the merged event is forwarded to the stream channel.
//   - Terminal events (completed/failed) flush immediately without waiting.
//   - ToolCall start events (from update.ToolCall) flush any pending batch first.
type toolCallDebouncer struct {
	mu      sync.Mutex
	pending map[string]*pendingToolUpdate // toolCallID → accumulated update
	ch      chan<- StreamEvent
	// emit overrides ch when set (the session's event pump, see acp_pump.go):
	// a tool update must go through the same ordered destination as the content
	// around it, otherwise it can overtake the text it belongs between.
	emit func(StreamEvent)
	conn *ACPConn
	// sessionID is the ACP session this debouncer's route belongs to. It is
	// carried so the tool-output merger (and pending state) key by session:
	// a pooled connection serves several sessions at once and toolCallIds are
	// only unique within a session.
	sessionID   string
	mergeOutput SessionToolOutputMerger
}

type pendingToolUpdate struct {
	event    StreamEvent
	timer    *time.Timer
	rawInput any // latest RawInput from ACP (for merging)
}

const toolDebounceInterval = 50 * time.Millisecond

// newToolCallDebouncer creates a debouncer that forwards merged events to ch.
// The tool-output merger is per ACP session even though the debouncer itself
// is owned by one session's route: toolCallId is only unique per session, so
// the merger keys its state by the session id the route belongs to.
func newToolCallDebouncer(ch chan<- StreamEvent, conn *ACPConn) *toolCallDebouncer {
	return &toolCallDebouncer{
		pending:     make(map[string]*pendingToolUpdate),
		mergeOutput: newSessionToolOutputMerger(conn),
		ch:          ch,
		conn:        conn,
	}
}

// newToolCallDebouncerForSession creates a debouncer scoped to one ACP
// session. The session id is part of every key in the merger and pending
// tables, so two sessions sharing one toolCallId cannot see each other's
// input or output.
func newToolCallDebouncerForSession(acpSessionID string, ch chan<- StreamEvent, conn *ACPConn) *toolCallDebouncer {
	d := newToolCallDebouncer(ch, conn)
	d.sessionID = acpSessionID
	return d
}

// newToolCallDebouncerWithSink is newToolCallDebouncer with an explicit
// destination (the session's event pump). ch is kept for the rare paths that
// still write it directly.
func newToolCallDebouncerWithSink(ch chan<- StreamEvent, emit func(StreamEvent), conn *ACPConn) *toolCallDebouncer {
	d := newToolCallDebouncer(ch, conn)
	d.emit = emit
	return d
}

// newToolCallDebouncerWithSinkForSession is newToolCallDebouncerWithSink
// scoped to one ACP session.
func newToolCallDebouncerWithSinkForSession(acpSessionID string, ch chan<- StreamEvent, emit func(StreamEvent), conn *ACPConn) *toolCallDebouncer {
	d := newToolCallDebouncerWithSink(ch, emit, conn)
	d.sessionID = acpSessionID
	return d
}

// send forwards one event to whichever destination this debouncer was built for.
func (d *toolCallDebouncer) send(ev StreamEvent) {
	if d.emit != nil {
		d.emit(ev)
		return
	}
	forwardACPEvent(d.ch, ev)
}

// handleToolCallUpdate processes a ToolCallUpdate through the debouncer.
// Returns true if the event was buffered (caller should NOT forward it directly).
func (d *toolCallDebouncer) handleToolCallUpdate(tcu acp.SessionToolCallUpdate) bool {
	toolCallID := d.key(tcu.ToolCallId)
	backendID := ""
	if d.conn != nil {
		backendID = d.conn.BackendID()
	}
	event := mapACPToolCallUpdate(tcu, backendID, d.conn)

	// Terminal events (completed/failed) flush immediately.
	if event.Tool != nil && event.Tool.Done {
		d.flushToolID(toolCallID)
		d.send(event)
		return true
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if existing, ok := d.pending[toolCallID]; ok {
		// Merge: overwrite with latest data, but preserve input/ToolMeta
		// if the new event doesn't carry them. ACP agents send _meta.toolResponse
		// updates without rawInput, which would otherwise zero out the input
		// extracted from an earlier rawInput-carrying update.
		if event.Tool != nil && existing.event.Tool != nil {
			if event.Tool.Input == "" && existing.event.Tool.Input != "" {
				event.Tool.Input = existing.event.Tool.Input
			}
			// Preserve the sub-agent parent link if this delta omitted it (some
			// ACP updates carry only toolResponse/_meta without the parent key).
			if event.Tool.ParentToolCallID == "" && existing.event.Tool.ParentToolCallID != "" {
				event.Tool.ParentToolCallID = existing.event.Tool.ParentToolCallID
			}
		}
		if event.ToolMeta == nil && existing.event.ToolMeta != nil {
			event.ToolMeta = existing.event.ToolMeta
		}
		existing.event = event
		if raw, ok := tcu.RawInput.Value(); ok {
			existing.rawInput = rawJSONValue(raw)
		}
		// Timer is already running — just wait for it.
		return true
	}

	// First update for this tool ID — start debounce timer.
	pending := &pendingToolUpdate{
		event: event,
	}
	if raw, ok := tcu.RawInput.Value(); ok {
		pending.rawInput = rawJSONValue(raw)
	}
	d.pending[toolCallID] = pending

	pending.timer = time.AfterFunc(toolDebounceInterval, func() {
		d.flushToolID(toolCallID)
	})
	return true
}

// handleToolCall processes an initial ToolCall event. It flushes any pending
// batch for the same tool ID (shouldn't happen normally, but be safe).
func (d *toolCallDebouncer) handleToolCall(tc acp.SessionUpdateToolCall) {
	d.flushToolID(d.key(tc.ToolCallId))
}

// key namespaces a toolCallId by this debouncer's ACP session. Empty when the
// debouncer was created without one (tests, legacy callers) keeps the bare id.
func (d *toolCallDebouncer) key(id acp.ToolCallId) string {
	if d.sessionID == "" {
		return string(id)
	}
	return d.sessionID + "\x00" + string(id)
}

// flushToolID sends the pending merged event for a tool ID and removes it.
func (d *toolCallDebouncer) flushToolID(toolCallID string) {
	d.mu.Lock()
	pending, ok := d.pending[toolCallID]
	if !ok {
		d.mu.Unlock()
		return
	}
	delete(d.pending, toolCallID)
	d.mu.Unlock()

	if pending.timer != nil {
		pending.timer.Stop()
	}
	d.send(pending.event)
}

// flushAll sends all pending events immediately. Called when the session ends.
func (d *toolCallDebouncer) flushAll() {
	d.mu.Lock()
	pendings := make(map[string]*pendingToolUpdate, len(d.pending))
	for k, v := range d.pending {
		pendings[k] = v
	}
	d.pending = make(map[string]*pendingToolUpdate)
	d.mu.Unlock()

	for _, pending := range pendings {
		if pending.timer != nil {
			pending.timer.Stop()
		}
		d.send(pending.event)
	}
}
