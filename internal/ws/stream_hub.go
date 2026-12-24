package ws

import (
	"encoding/json"
	"log/slog"
	"strings"
	"sync"

	"clawbench/internal/ai"
	"clawbench/internal/model"
)

// ContextStateUsage represents the persisted usage state for a session,
// used as a DB fallback when no live ACP connection is available.
// Embeds ai.UsageState for compile-time parity with service.UsageStatePersist
// — both must serialize identical JSON shapes for DB/WS consistency.
type ContextStateUsage = ai.UsageState

// payloadKeyMessageID is the chat_stream payload field carrying a message's DB
// row id, shared by the user_message / queue_drain / queue_inject payloads.
const payloadKeyMessageID = "messageId"

// JSON payload keys reused across the stream payload builders (goconst):
// "message_id" is the assistant row id on stream_start/split/finalize, and
// "content" is the text field shared by content/user_message/system_message.
const (
	payloadKeyMessageIDSnake = "message_id"
	payloadKeyContent        = "content"
	payloadKeySessionID      = "sessionId"
)

// eventTypeUserMessage is the chat_stream event type announcing a user row that
// was just materialized (live broadcast and subscribe-time recovery alike).
const eventTypeUserMessage = "user_message"

// GetContextStateUsageFunc is a function that retrieves persisted usage state
// for a session. Injected by the service layer to avoid circular imports.
type GetContextStateUsageFunc func(sessionID string) *ContextStateUsage

// LiveStreamState is one in-flight stream's subscribe-time recovery state: the
// streaming assistant row id, the question that run answers (id 0 and empty
// content when the run has no question, e.g. a scheduled task), and the
// streaming row's speaker (group-member row id; empty for ordinary turns).
type LiveStreamState struct {
	MessageID       int64
	QuestionID      int64
	QuestionContent string
	QuestionSource  string // chat_history.source of the question, empty for manual input.
	// QuestionFiles are the question row's attachments, carried so the
	// recovery user_message renders the same bubble the live broadcast would
	// have. Omitting them left a late subscriber's bubble with NO attachment
	// cards at all, and nothing ever repaired it: the frontend's
	// rebuildFromDb keeps a _remote bubble as-is instead of adopting the DB
	// row, so the loss was permanent until a full reload. Direct sends were
	// immune only because their optimistic bubble already carried the files
	// and won the id dedupe — which is why it showed up exclusively on
	// messages that were QUEUED while a turn ran.
	QuestionFiles []model.FileEntry
	SpeakerID     string
}

// StreamStateLookupFunc returns EVERY live run's state for a session, newest
// row first. A session normally has one in-flight stream, but a group turn can
// run several members CONCURRENTLY on one timeline (parallel speaking), and a
// client that subscribes mid-flight must be told about all of them — otherwise
// it recovers only one bubble and the rest appear only after the run ends.
//
// Injected by the service layer to avoid a circular import.
type StreamStateLookupFunc func(sessionID string) []LiveStreamState

// StreamHub manages session-scoped streaming event fan-out via WebSocket.
// It replaces the single-consumer SSE channel with multi-client WS delivery.
// Clients subscribe to specific sessions to receive their streaming events.
type StreamHub struct {
	mu                sync.RWMutex
	subscribers       map[string]map[string]struct{} // sessionID -> set of clientIDs
	mgr               *Manager
	getContextUsageFn GetContextStateUsageFunc // injected by service layer
	storeEventFn      func(ServerMessage)      // injected by service layer (write-ahead)
	streamStateFn     StreamStateLookupFunc    // injected by service layer
}

// SetGetContextStateUsageFunc injects a function that retrieves persisted usage
// state from DB. Called by the service layer during initialization to avoid
// circular imports.
func (h *StreamHub) SetGetContextStateUsageFunc(fn GetContextStateUsageFunc) {
	h.getContextUsageFn = fn
}

// SetEventStoreFunc injects a function that persists notifiable WS events
// (write-ahead). Called by the service layer to avoid circular imports.
func (h *StreamHub) SetEventStoreFunc(fn func(ServerMessage)) {
	h.mu.Lock()
	h.storeEventFn = fn
	h.mu.Unlock()
}

// SetStreamStateLookupFunc injects the lookup for a session's live run state
// (streaming row id + the question it answers). Called by the service layer at
// init, mirroring SetGetContextStateUsageFunc.
func (h *StreamHub) SetStreamStateLookupFunc(fn StreamStateLookupFunc) {
	h.mu.Lock()
	h.streamStateFn = fn
	h.mu.Unlock()
}

// NewStreamHub creates a StreamHub associated with the given Manager.
func NewStreamHub(mgr *Manager) *StreamHub {
	return &StreamHub{
		subscribers: make(map[string]map[string]struct{}),
		mgr:         mgr,
	}
}

// Manager returns the Manager associated with this StreamHub.
func (h *StreamHub) Manager() *Manager {
	return h.mgr
}

// Subscribe adds a client as a subscriber to a session's streaming events.
func (h *StreamHub) Subscribe(clientID, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.subscribers[sessionID] == nil {
		h.subscribers[sessionID] = make(map[string]struct{})
	}
	h.subscribers[sessionID][clientID] = struct{}{}

	// INFO, not Debug: this is the only record of which client owns a session's
	// stream, and a lost subscription is invisible otherwise (events are then
	// dropped with reason=no_subscribers, with no way to tell whether the
	// subscribe ever arrived). Deliberately verbose for diagnosis.
	slog.Info("streamhub: client subscribed to session",
		"client_id", clientID, "session_id", sessionID, "subscribers_now", len(h.subscribers[sessionID]))
}

// Unsubscribe removes a client from a session's streaming events.
func (h *StreamHub) Unsubscribe(clientID, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if subs, ok := h.subscribers[sessionID]; ok {
		_, wasSubscribed := subs[clientID]
		delete(subs, clientID)
		if len(subs) == 0 {
			delete(h.subscribers, sessionID)
		}
		if wasSubscribed {
			slog.Info("streamhub: client unsubscribed from session",
				"client_id", clientID, "session_id", sessionID, "remaining", len(subs))
		}
	}
}

// UnsubscribeAll removes a client from all session subscriptions.
// Called when a WS client disconnects.
func (h *StreamHub) UnsubscribeAll(clientID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	var removed []string
	for sessionID, subs := range h.subscribers {
		if _, ok := subs[clientID]; ok {
			removed = append(removed, sessionID)
		}
		delete(subs, clientID)
		if len(subs) == 0 {
			delete(h.subscribers, sessionID)
		}
	}
	// INFO so the disconnect side of a lost subscription is on the record too:
	// the teardown is what silently removes a session's only subscriber, and a
	// later `done` then drops with reason=no_subscribers.
	if len(removed) > 0 {
		slog.Info("streamhub: client unsubscribed from ALL sessions",
			"client_id", clientID, "sessions", removed)
	}
}

// IsSubscribed reports whether clientID is currently subscribed to sessionID.
func (h *StreamHub) IsSubscribed(clientID, sessionID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	_, ok := h.subscribers[sessionID][clientID]
	return ok
}

// HasSubscribers returns true if any client is subscribed to the session.
func (h *StreamHub) HasSubscribers(sessionID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	subs, ok := h.subscribers[sessionID]
	return ok && len(subs) > 0
}

// SubscriberCount returns how many clients are subscribed to a session.
// Used by the drop-diagnostics path to cross-check the "no subscribers"
// decision against the per-client subscription table.
func (h *StreamHub) SubscriberCount(sessionID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return len(h.subscribers[sessionID])
}

// Emit fans out a streaming event to all subscribed WS clients for a session.
//
// Ordering: events reach this function from the executor's single event-loop
// goroutine, already in arrival order (streamCoalescer flushes on that same
// goroutine), and a WebSocket is an ordered stream — the write order IS the
// client's render order. Nothing here may be handed to another goroutine.
//
// There used to be a per-session ordered sender in front of this (a queue
// drained by one goroutine per session, with a resend buffer). It was never
// constructed — hub.sender had zero call sites since the day it landed — so this
// inline fan-out was already the only path in production. A dropped stretch is
// recovered by the delivery layer's replay buffer and by the client noticing a
// stream_seq gap, not by that layer.
func (h *StreamHub) Emit(sessionID string, event ai.StreamEvent) {
	emitChatStreamInline(h, sessionID, event)
}

// deliverSubscribers hands one already-built envelope to every subscriber of
// the session.
//
// It no longer reports delivery: the only caller fans out inline on the
// producer's goroutine, and a client that misses a frame (its send queue was
// full) re-reads it from the replay buffer on reconnect. The bool this used to
// return existed for the per-session resend loop, which is gone.
func (h *StreamHub) deliverSubscribers(sessionID string, msg ServerMessage) {
	// Fan out to subscribers
	h.mu.RLock()
	subs, ok := h.subscribers[sessionID]
	if !ok || len(subs) == 0 {
		h.mu.RUnlock()
		// No subscriber: nothing to deliver. The client fetches history when it
		// subscribes, so an unwatched session never loses anything.
		return
	}
	// Copy subscriber list to avoid holding lock during sends
	clientIDs := make([]string, 0, len(subs))
	for id := range subs {
		clientIDs = append(clientIDs, id)
	}
	h.mu.RUnlock()

	// Send to each subscriber
	for _, clientID := range clientIDs {
		h.mgr.SendToClient(clientID, msg)
	}
}

// buildChatStreamMessage converts a StreamEvent into its chat_stream envelope.
// ok is false for events with no wire payload (they are dropped, as before).
func buildChatStreamMessage(sessionID string, event ai.StreamEvent) (ServerMessage, bool) {
	payload := StreamEventToPayload(event)
	if payload == nil {
		return ServerMessage{}, false
	}
	return ServerMessage{
		Type:  MessageTypeEvent,
		ID:    GenerateEventID(),
		Event: "chat_stream",
		Data: ChatStreamData{
			SessionID: sessionID,
			EventType: event.Type,
			Payload:   payload,
			MessageID: event.StreamingMessageID,
			StreamSeq: event.StreamSeq,
		},
	}, true
}

// storeEventIfNotifiable runs the injected write-ahead hook for event types it
// covers. The hook is only invoked when set; whether to actually persist is
// StoreNotifiableEvent's decision (it skips when every client is connected).
func (h *StreamHub) storeEventIfNotifiable(msg ServerMessage, eventType string) {
	if eventType != eventTypeUserMessage {
		return
	}
	h.mu.RLock()
	storeFn := h.storeEventFn
	h.mu.RUnlock()
	if storeFn != nil {
		storeFn(msg)
	}
}

// EmitToSession emits a StreamEvent to all subscribers of a session.
// This is a convenience function that retrieves the Manager and StreamHub,
// checking for nil and subscriber presence. Use this instead of duplicating
// the nil-check pattern at each call site.
func EmitToSession(sessionID string, event ai.StreamEvent) {
	mgr := GetManager()
	if mgr == nil {
		recordDeliveryDrop(DropReasonNoManager, sessionID, event.Type)
		return
	}
	hub := mgr.StreamHub()
	if hub == nil {
		recordDeliveryDrop(DropReasonNoManager, sessionID, event.Type)
		return
	}
	if !hub.HasSubscribers(sessionID) {
		// No live subscriber: nothing to deliver. Record it — silently
		// returning here is what previously made a lost subscription
		// indistinguishable from a backend that never sent anything.
		//
		// The diagnostic payload is built lazily (only when the drop is
		// actually logged, not on every suppressed repeat) and distinguishes
		// "no client at all" from "clients connected but none subscribed to
		// THIS session" — the silent failure that leaves a UI stuck mid-stream.
		recordDeliveryDropWithDiagnostics(DropReasonNoSubscribers, sessionID, event.Type, func() []any {
			return mgr.SubscriptionDiagnostics(sessionID)
		})
		// Still hand the event to the write-ahead store. Emit is the ONLY place
		// that persists notifiable events, so returning here outright dropped
		// them for good: a user_message sent while the client was mid-reconnect
		// was never delivered AND never stored, so the reconnect replay could
		// not recover it either — the client then rendered the assistant reply
		// with no question above it until a full history reload.
		//
		// StoreNotifiableEvent decides for itself whether to persist (it skips
		// when every client is connected), so calling it unconditionally here
		// keeps that policy in one place.
		if msg, ok := buildChatStreamMessage(sessionID, event); ok {
			hub.storeEventIfNotifiable(msg, event.Type)
		}
		return
	}
	hub.Emit(sessionID, event)
}

// StreamEventToPayload converts an ai.StreamEvent to the payload data
// that was previously written as SSE `data:` fields. The payload format
// is kept identical to the SSE format for frontend compatibility.
func StreamEventToPayload(event ai.StreamEvent) any { //nolint:gocyclo // one branch per stream-event type; splitting would not simplify it
	// Simple empty-payload signal events
	switch event.Type {
	case "thinking_done":
		// thinking_done carries the parent so the frontend closes the thinking
		// block of the sub-agent that finished, not whichever block happens to
		// be last (concurrent sub-agents interleave on the wire).
		payload := map[string]any{}
		if event.ParentToolCallID != "" {
			payload["parent_tool_call_id"] = event.ParentToolCallID
		}
		if event.MemberName != "" {
			payload["member_name"] = event.MemberName
		}
		if event.MemberColor != "" {
			payload["member_color"] = event.MemberColor
		}
		return payload
	case "done", "replay_done":
		return map[string]any{}
	case "content_reset":
		// A failed ACP Prompt is retried after a respawn, and the retry re-emits
		// the whole reply. The executor clears its accumulated blocks and the DB
		// row (session_executor's content_reset branch) so the retry's content
		// does not stack onto the failed attempt's partial output — but the
		// frontend has its own accumulator and can only clear it if this event
		// actually reaches it. Without a payload here StreamEventToPayload
		// returned nil, Emit skipped the event, and the first attempt's partial
		// reply stayed on screen with the retry appended after it: one reply
		// rendered as two concatenated segments, healed only by a session switch
		// (which rebuilds the array from the DB). It carries no data — the reset
		// is scoped by the envelope's message_id.
		return map[string]any{}
	}

	switch event.Type {
	case payloadKeyContent, "thinking":
		return simpleTextPayload(event)
	case "tool_use":
		return toolUsePayload(event)
	case "tool_result":
		return toolResultPayload(event)
	case "card":
		// A card block the platform planted mid-turn (the dialog ask card an
		// ACP form elicitation becomes): the payload IS the block, in the same
		// JSON shape the history row stores, so the client appends it to the
		// message it belongs to.
		return event.Card
	case "metadata":
		return event.Meta
	case "cancelled":
		return map[string]string{"reason": "cancelled"}
	case "error":
		return errorPayload(event)
	case "warning":
		return warningPayload(event)
	case eventTypeUserMessage:
		return userMessagePayload(event)
	case "system_message":
		return systemMessagePayload(event)
	case "stream_start":
		return streamStartPayload(event)
	case "stream_split":
		return streamSplitPayload(event)
	case "stream_finalize":
		return streamFinishPayload(event)
	case "final_blocks":
		// The turn's finalized content, handed over by the service layer after
		// Finalize. The client adopts it wholesale; without a payload builder
		// Emit would skip the frame and the client would fall back to
		// reconciling live text against the DB snapshot (which can duplicate a
		// reply — see mergeStreamBlocks).
		//
		// Tool blocks go out in the SLIM shape (model.SlimBlocks — the same shape
		// the row holds): their input/output stay in chat_tool_calls and reach
		// the browser through the tool-detail loader, so a turn with dozens of
		// large tool results cannot balloon this frame. Thinking text is full.
		return map[string]any{"blocks": model.SlimBlocks(event.Blocks)}
	case "queue_drain":
		return queueDrainPayload(event)
	case "queue_inject":
		return queueInjectPayload(event)
	case "queue_cancel":
		return queueCancelPayload(event)
	case "queue_added":
		return queueAddedPayload(event)
	case "queue_reordered":
		return queueReorderedPayload(event)
	case "team_update":
		return event.Team
	case "retry_notice":
		// Transient "the agent is retrying upstream" notice. It has no block and
		// no DB row: the frontend shows it as a hint and drops it on the next
		// content or terminal event. Without a payload here StreamEventToPayload
		// returns nil and Emit skips the event, leaving the user with a bare
		// spinner for the ~85s an agent spends retrying a 429.
		//
		// Built as a map rather than returning the pointer: a nil
		// *RetryNoticeData boxed in `any` is NOT nil, so Emit would happily send
		// `null` to clients.
		payload := map[string]any{}
		if event.RetryNotice != nil {
			if event.RetryNotice.Attempt > 0 {
				payload["attempt"] = event.RetryNotice.Attempt
			}
			if event.RetryNotice.Message != "" {
				payload["message"] = event.RetryNotice.Message
			}
			if event.RetryNotice.HTTPStatus != 0 {
				payload["http_status"] = event.RetryNotice.HTTPStatus
			}
		}
		return payload
	default:
		return acpStatePayload(event)
	}
}

// simpleTextPayload maps a bare-text event (content/thinking) to its keyed value.
// Sub-agent content carries parent_tool_call_id so the frontend can group it
// under the Agent card that spawned it.
func simpleTextPayload(event ai.StreamEvent) any {
	payload := map[string]string{}
	if event.Type == "thinking" {
		payload["text"] = event.Content
		// The block's stable identity, so the client can key its thinking block
		// from the moment it appears instead of inferring it from a later DB
		// snapshot (which mispaired blocks when the two sides disagreed on
		// ordering). Absent only for events from a backend that predates this.
		if event.ThinkID != "" {
			payload["think_id"] = event.ThinkID
		}
	} else {
		payload[payloadKeyContent] = event.Content
	}
	if event.ParentToolCallID != "" {
		payload["parent_tool_call_id"] = event.ParentToolCallID
	}
	if event.MemberName != "" {
		payload["member_name"] = event.MemberName
	}
	if event.MemberColor != "" {
		payload["member_color"] = event.MemberColor
	}
	return payload
}

// streamStartPayload builds the stream_start message payload. Returns nil when
// no StreamStart data is attached (the event is then skipped downstream).
//
// The speaker key is omitted when empty (ordinary single-agent turns) so the
// payload shape is unchanged for existing clients.
func streamStartPayload(event ai.StreamEvent) any {
	if event.StreamStart == nil {
		return nil
	}
	payload := map[string]any{payloadKeyMessageIDSnake: event.StreamStart.MessageID}
	if event.StreamStart.SpeakerID != "" {
		payload["agent_id"] = event.StreamStart.SpeakerID
	}
	return payload
}

// streamSplitPayload carries the new "after" assistant row opened when a
// mid-turn injection split the assistant reply in two.
func streamSplitPayload(event ai.StreamEvent) any {
	if event.StreamSplit == nil {
		return nil
	}
	return map[string]any{payloadKeyMessageIDSnake: event.StreamSplit.MessageID}
}

// streamFinishPayload carries the streaming row id of a producer turn that just
// ended (group chats: one member turn). Returns nil when no StreamFinish data is
// attached (the event is then skipped downstream).
func streamFinishPayload(event ai.StreamEvent) any {
	if event.StreamFinish == nil {
		return nil
	}
	return map[string]any{payloadKeyMessageIDSnake: event.StreamFinish.MessageID}
}

// acpStatePayload handles ACP state update event types (mode, config, commands, etc.)
func acpStatePayload(event ai.StreamEvent) any {
	switch event.Type {
	case "mode_update":
		return event.Mode
	case "config_update":
		return event.Config
	case "config_options_update":
		// Agent-specific select options (e.g. codex's Fast mode). Wrapped in
		// "options" rather than sent bare so the payload shape stays an object
		// and can gain sibling fields later without breaking clients.
		//
		// An EMPTY (but non-nil) slice is a real signal — the current model no
		// longer supports the option — so it must not be turned into nil here
		// (nil makes Emit skip the event and the client keeps a dead toggle).
		if event.ConfigOptions == nil {
			return nil
		}
		return map[string]any{"options": event.ConfigOptions}
	case "commands_update":
		if event.Commands == nil {
			return nil
		}
		return map[string]any{"commands": event.Commands}
	case "thinking_effort_update":
		return event.ThinkingEffort
	case "model_list_update":
		return event.ModelList
	case "plan_update":
		return event.Plan
	case "usage_update":
		return event.Usage
	default:
		return nil
	}
}

func toolUsePayload(event ai.StreamEvent) any {
	if event.Tool == nil {
		return nil
	}
	payload := map[string]any{
		"name": event.Tool.Name,
		"id":   event.Tool.ID,
		"done": event.Tool.Done,
		// Always present, like done: the frame that starts a queued call omits
		// it, and an absent key must not be read as "still queued" by a client
		// that merges frames in place.
		"queued": event.Tool.Queued,
	}
	if event.Tool.Status != "" {
		payload["status"] = event.Tool.Status
	}
	if event.Tool.ParentToolCallID != "" {
		payload["parent_tool_call_id"] = event.Tool.ParentToolCallID
	}
	if event.MemberName != "" {
		payload["member_name"] = event.MemberName
	}
	if event.MemberColor != "" {
		payload["member_color"] = event.MemberColor
	}
	attachToolMeta(payload, event.ToolMeta)
	// Interactive tools: include input so frontend can render permission UI
	nameLower := strings.ToLower(event.Tool.Name)
	if nameLower == "askuserquestion" || nameLower == "permissionapproval" {
		var input any
		if event.Tool.Input != "" {
			_ = json.Unmarshal([]byte(event.Tool.Input), &input)
		}
		if _, ok := input.(map[string]any); !ok {
			input = map[string]any{}
		}
		payload["input"] = input
	}
	return payload
}

func toolResultPayload(event ai.StreamEvent) any {
	if event.Tool == nil {
		return nil
	}
	payload := map[string]any{
		"id": event.Tool.ID,
	}
	if event.Tool.Name != "" {
		payload["name"] = event.Tool.Name
	}
	if event.Tool.Status != "" {
		payload["status"] = event.Tool.Status
	}
	if event.Tool.ParentToolCallID != "" {
		payload["parent_tool_call_id"] = event.Tool.ParentToolCallID
	}
	if event.MemberName != "" {
		payload["member_name"] = event.MemberName
	}
	if event.MemberColor != "" {
		payload["member_color"] = event.MemberColor
	}
	attachToolMeta(payload, event.ToolMeta)
	return payload
}

func attachToolMeta(payload map[string]any, meta *ai.ToolCallMeta) {
	if meta == nil {
		return
	}
	if meta.Summary != "" {
		payload["summary"] = meta.Summary
	}
	if meta.DisplayName != "" {
		payload["display_name"] = meta.DisplayName
	}
	if meta.FilePath != "" {
		payload["file_path"] = meta.FilePath
	}
	if meta.DurationMs > 0 {
		payload["duration_ms"] = meta.DurationMs
	}
}

func userMessagePayload(event ai.StreamEvent) any {
	if event.UserMessage == nil {
		return nil
	}
	payload := map[string]any{
		payloadKeyMessageID: event.UserMessage.MessageID,
		payloadKeyContent:   event.UserMessage.Content,
	}
	if len(event.UserMessage.Files) > 0 {
		payload["files"] = event.UserMessage.Files
	}
	if event.UserMessage.SenderClientID != "" {
		payload["senderClientId"] = event.UserMessage.SenderClientID
	}
	if event.UserMessage.QueueID != "" {
		payload["queueId"] = event.UserMessage.QueueID
	}
	if event.UserMessage.Source != "" {
		payload["source"] = event.UserMessage.Source
	}
	// Merge-only mid-turn injection: carried so the LIVE bubble shows the
	// "回复已并入上一轮" hint immediately, matching what a reload reads back from
	// chat_history.injected. Without it the hint only appeared after switching
	// away and back (the DB path), never while the reply was still streaming.
	if event.UserMessage.Injected {
		payload["injected"] = true
	}
	return payload
}

// systemMessagePayload carries a role='system' timeline row (a group membership
// change) so it can be appended live. Returns nil when no SystemMessage data is
// attached (the event is then skipped downstream). messageId is the frontend's
// dedup key.
func systemMessagePayload(event ai.StreamEvent) any {
	if event.SystemMessage == nil {
		return nil
	}
	return map[string]any{
		payloadKeyMessageID: event.SystemMessage.MessageID,
		payloadKeyContent:   event.SystemMessage.Content,
	}
}

// queueAddedPayload announces a message that was just enqueued (it has no
// chat_history row yet, so no message id). Clients add it to the queue panel;
// the sender skips its own echo via senderClientId.
func queueAddedPayload(event ai.StreamEvent) any {
	if event.QueueAdded == nil {
		return nil
	}
	payload := map[string]any{
		"queueId": event.QueueAdded.QueueID,
		"text":    event.QueueAdded.Text,
	}
	if len(event.QueueAdded.Files) > 0 {
		payload["files"] = event.QueueAdded.Files
	}
	if event.QueueAdded.SenderClientID != "" {
		payload["senderClientId"] = event.QueueAdded.SenderClientID
	}
	if event.QueueAdded.Source != "" {
		payload["source"] = event.QueueAdded.Source
	}
	return payload
}

// queueReorderedPayload carries the queue's full new order. It is deliberately
// the whole list rather than a moved id: every device replaces its local order,
// so clients cannot drift apart when one of them missed the drag.
func queueReorderedPayload(event ai.StreamEvent) any {
	if event.QueueReordered == nil {
		return nil
	}
	return map[string]any{
		payloadKeySessionID: event.QueueReordered.SessionID,
		"queueIds":          event.QueueReordered.QueueIDs,
	}
}

func errorPayload(event ai.StreamEvent) any {
	payload := map[string]any{"error": event.Error}
	if event.Reason != "" {
		payload["reason"] = event.Reason
	}
	if event.ErrorCode != 0 {
		payload["error_code"] = event.ErrorCode
	}
	if event.HTTPStatus != 0 {
		payload["http_status"] = event.HTTPStatus
	}
	if event.ErrorSource != "" {
		payload["error_source"] = event.ErrorSource
	}
	if event.ErrorDetail != "" {
		payload["error_detail"] = event.ErrorDetail
	}
	if event.LoginCmd != "" {
		payload["login_cmd"] = event.LoginCmd
	}
	if event.LoginHint != "" {
		payload["login_hint"] = event.LoginHint
	}
	if event.Backend != "" {
		payload["backend"] = event.Backend
	}
	if event.LoginQR {
		payload["login_qr"] = true
	}
	return payload
}

func warningPayload(event ai.StreamEvent) any {
	payload := map[string]any{"text": event.Content}
	if event.Reason != "" {
		payload["reason"] = event.Reason
	}
	if event.ErrorCode != 0 {
		payload["error_code"] = event.ErrorCode
	}
	if event.HTTPStatus != 0 {
		payload["http_status"] = event.HTTPStatus
	}
	if event.ErrorSource != "" {
		payload["error_source"] = event.ErrorSource
	}
	if event.ErrorDetail != "" {
		payload["error_detail"] = event.ErrorDetail
	}
	if event.LoginCmd != "" {
		payload["login_cmd"] = event.LoginCmd
	}
	if event.LoginHint != "" {
		payload["login_hint"] = event.LoginHint
	}
	if event.Backend != "" {
		payload["backend"] = event.Backend
	}
	if event.LoginQR {
		payload["login_qr"] = true
	}
	return payload
}

func queueDrainPayload(event ai.StreamEvent) any {
	if event.QueueEvent == nil {
		return nil
	}
	return map[string]any{
		payloadKeySessionID: event.QueueEvent.SessionID,
		"queueId":           event.QueueEvent.QueueID,
		payloadKeyMessageID: event.QueueEvent.MessageID,
	}
}

// queueInjectPayload carries a message that joined the RUNNING turn (the queued
// bubble's "insert" action). Clients clear that bubble's pending state but must
// NOT open a new assistant placeholder — the reply already in flight continues.
func queueInjectPayload(event ai.StreamEvent) any {
	if event.QueueEvent == nil {
		return nil
	}
	return map[string]any{
		payloadKeySessionID: event.QueueEvent.SessionID,
		"queueId":           event.QueueEvent.QueueID,
		payloadKeyMessageID: event.QueueEvent.MessageID,
	}
}

func queueCancelPayload(event ai.StreamEvent) any {
	if event.QueueEvent == nil {
		return nil
	}
	payload := map[string]any{
		payloadKeySessionID: event.QueueEvent.SessionID,
	}
	if len(event.QueueEvent.QueueIDs) > 0 {
		payload["queueIds"] = event.QueueEvent.QueueIDs
	}
	return payload
}

// EmitACPStateEvents sends cached ACP state as chat_stream events to a client.
// Called when a client subscribes to a running session, to replicate the
// SSE re-emit-on-connect behavior.
func (h *StreamHub) EmitACPStateEvents(clientID, sessionID string) {
	s := ai.GetACPConnManager().GetCachedStateByClawbenchSID(sessionID)
	if s.Mode != nil || s.Config != nil || s.Effort != nil || s.ConfigOptions != nil || len(s.Commands) > 0 || s.ModelList != nil || s.Plan != nil || s.Usage != nil {
		h.emitACPState(clientID, sessionID, s)
	} else if h.getContextUsageFn != nil {
		// No live ACP connection — fall back to DB for usage only.
		// Mode/thinking effort are not restored from DB here because agents
		// re-emit them on reconnect; only usage (cumulative tokens/cost)
		// needs DB persistence to survive server restarts.
		if usage := h.getContextUsageFn(sessionID); usage != nil {
			h.emitStateEvent(clientID, sessionID, "usage_update", usage)
			slog.Debug("streamhub: re-emitted DB usage on subscribe", "session_id", sessionID, "client_id", clientID)
		}
	}
}

func (h *StreamHub) emitACPState(clientID, sessionID string, s ai.ACPCachedState) {
	if s.Mode != nil {
		h.emitStateEvent(clientID, sessionID, "mode_update", s.Mode)
	}
	if s.Config != nil {
		h.emitStateEvent(clientID, sessionID, "config_update", s.Config)
	}
	if s.Effort != nil {
		h.emitStateEvent(clientID, sessionID, "thinking_effort_update", s.Effort)
	}
	if s.ConfigOptions != nil {
		h.emitStateEvent(clientID, sessionID, "config_options_update", map[string]any{"options": s.ConfigOptions})
	}
	if len(s.Commands) > 0 {
		h.emitStateEvent(clientID, sessionID, "commands_update", map[string]any{"commands": s.Commands})
	}
	if s.ModelList != nil {
		h.emitStateEvent(clientID, sessionID, "model_list_update", s.ModelList)
	}
	if s.Plan != nil {
		h.emitStateEvent(clientID, sessionID, "plan_update", s.Plan)
	}
	if s.Usage != nil {
		h.emitStateEvent(clientID, sessionID, "usage_update", s.Usage)
	}
	slog.Debug("streamhub: re-emitted cached ACP state on subscribe", "session_id", sessionID, "client_id", clientID)
}

// EmitStreamStartEvent sends a stream_start chat_stream event to a single
// client, carrying the streaming assistant row's id and, for a group turn, the
// speaker (member row id). The speaker must ride along: this is the
// subscribe-time recovery emit, and a client that switched away and back
// creates its placeholder from it — without the speaker the group speaker
// header would be missing for the rest of the turn. Mirrors the broadcast
// path's streamStartPayload, which carries the same key.
func (h *StreamHub) EmitStreamStartEvent(clientID, sessionID string, messageID int64, speakerID string) {
	payload := map[string]any{payloadKeyMessageIDSnake: messageID}
	if speakerID != "" {
		payload["agent_id"] = speakerID
	}
	h.emitStateEvent(clientID, sessionID, "stream_start", payload)
}

// EmitUserMessageEvent sends a user_message chat_stream event to a single
// client. Used by the subscribe-time recovery path to hand a late subscriber
// the question its live stream_start refers to.
//
// The payload is built by the SAME builder as the live broadcast
// (userMessagePayload) rather than by hand. Hand-building it is what dropped
// `files`: the recovery copy carried only messageId+content, so a queued
// message's bubble came out with no attachment cards while the live broadcast
// of the very same row had them.
func (h *StreamHub) EmitUserMessageEvent(clientID, sessionID string, messageID int64, content string, files []model.FileEntry, source string) {
	payload := userMessagePayload(ai.StreamEvent{
		Type: eventTypeUserMessage,
		UserMessage: &ai.UserMessageData{
			MessageID: messageID,
			Content:   content,
			Files:     files,
			Source:    source,
		},
	})
	h.emitStateEvent(clientID, sessionID, eventTypeUserMessage, payload)
}

// EmitLiveRunStateToClient re-emits the state a client needs to render a run it
// subscribed to mid-flight: the question bubble, then the stream_start that
// anchors the reply to it.
//
// Why this must exist at all: the frontend buffers content/thinking/tool events
// that arrive with no streaming placeholder, and drains that buffer ONLY in its
// stream_start handler (useChatStream's sole replayBufferedEvents call site).
// stream_start is emitted once, at turn start — so a client that subscribes
// afterwards never sees one, and its buffered events would sit there until the
// next turn. Re-emitting it on subscribe is what unblocks them.
//
// The question MUST be emitted before the stream_start. A late subscriber has
// no question bubble (it missed the live user_message, or that event was
// dropped because it held no subscription at send time), so without this it
// renders the reply with nothing above it — the "assistant message but no user
// message" symptom, repairable only by a full history reload. The frontend's
// queue-panel rebuild is no substitute: it populates the queue panel, not the
// conversation.
//
// No-op when nothing is streaming, or when the run has no question (scheduled
// runs persist their prompt as a user row, but a run with no user row at all
// still gets its stream_start).
func (h *StreamHub) EmitLiveRunStateToClient(clientID, sessionID string) {
	h.mu.RLock()
	stateFn := h.streamStateFn
	h.mu.RUnlock()

	if stateFn == nil {
		return
	}
	states := stateFn(sessionID)
	if len(states) == 0 {
		return
	}
	// Emit every live stream, each anchored to its own question. A group turn
	// running members concurrently has one entry per member; a client that
	// subscribed mid-flight must learn about all of them, not just the newest
	// (the rest would otherwise stay invisible until the run ended).
	//
	// Ordering: the caller returns newest-first; emit oldest-first so the
	// placeholders are created in DB-id order and sort naturally.
	for i := len(states) - 1; i >= 0; i-- {
		st := states[i]
		if st.MessageID <= 0 {
			continue
		}
		if st.QuestionID > 0 {
			h.EmitUserMessageEvent(clientID, sessionID, st.QuestionID, st.QuestionContent, st.QuestionFiles, st.QuestionSource)
		}
		h.EmitStreamStartEvent(clientID, sessionID, st.MessageID, st.SpeakerID)
	}
}

// emitStateEvent sends a single chat_stream state event to a specific client.
func (h *StreamHub) emitStateEvent(clientID, sessionID, eventType string, payload any) {
	// Numbered like every other event of the session (see stream_seq.go): the
	// client's gap check must not see these as an unnumbered hole, and a client
	// that subscribes mid-flight must treat what it got as "from here on".
	seq := internalStreamSeq(sessionID)
	msg := ServerMessage{
		Type:  MessageTypeEvent,
		ID:    GenerateEventID(),
		Event: "chat_stream",
		Data: ChatStreamData{
			SessionID: sessionID,
			EventType: eventType,
			Payload:   payload,
			StreamSeq: seq,
		},
	}
	h.mgr.SendToClient(clientID, msg)
}

// internalStreamSeq numbers an event the ws layer produces itself (subscribe-time
// recovery). It is a plain per-session counter kept here, NOT ai's: these events
// are not part of the producing turn's stream, they only must not look like an
// unnumbered hole to the client.
func internalStreamSeq(sessionID string) int64 {
	internalSeqMu.Lock()
	defer internalSeqMu.Unlock()
	internalSeq++
	return ai.StreamSessionBase(sessionID) + ai.StreamSeqLaneSpan() + internalSeq
}

var (
	internalSeqMu sync.Mutex
	internalSeq   int64
)
