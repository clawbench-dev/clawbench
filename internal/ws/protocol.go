package ws

import "clawbench/internal/model"

// MessageTypeEvent is the type field for event messages sent from server to client.
const MessageTypeEvent = "event"

// StatusCardPending indicates a session has an answerable card waiting for the
// user (a confirm card from an MCP tool call or an ACP permission request, a
// blocking question). StatusCardResolved means the wait is over — answered,
// expired or cancelled.
const (
	StatusCardPending  = "card_pending"
	StatusCardResolved = "card_resolved"
)

// ServerMessage is a message sent from server to client.
type ServerMessage struct {
	Type  string `json:"type"`            // "event", "ping"
	ID    string `json:"id,omitempty"`    // event ID for ack (e.g., "evt_1706000000_1")
	Event string `json:"event,omitempty"` // "session_update", "task_update"
	Data  any    `json:"data,omitempty"`
	// Replayed is set only when this message is replayed from the subscription
	// replay buffer right after a WS reconnect (EventsHandler.GetBufferedEvents).
	// The frontend uses it to distinguish caught-up history from live events and
	// suppress stale completion popups/notifications after a page reload.
	Replayed bool `json:"replayed,omitempty"`
}

// ClientMessage is a message sent from client to server.
type ClientMessage struct {
	Type      string `json:"type"`                 // "pong", "subscribe", "unsubscribe", "cancel", "metrics_preference"
	SessionID string `json:"session_id,omitempty"` // for subscribe/unsubscribe/cancel

	// System-resource push preference (type "metrics_preference"). Absent
	// metrics_enabled means disabled, so the disable form is just
	// {"type":"metrics_preference","metrics_enabled":false}.
	MetricsEnabled    bool `json:"metrics_enabled,omitempty"`
	MetricsIntervalMs int  `json:"metrics_interval_ms,omitempty"`
}

// SessionUpdateData is the data payload for "session_update" events.
type SessionUpdateData struct {
	SessionID            string `json:"session_id"`
	Status               string `json:"status"` // "running", "completed", "cancelled", "card_pending", "card_resolved"
	HasNewMessages       bool   `json:"has_new_messages"`
	ResponsePreview      string `json:"response_preview,omitempty"`       // preview of AI's final reply with Markdown (for DingTalk)
	ResponsePreviewPlain string `json:"response_preview_plain,omitempty"` // Markdown-stripped preview (for Android/browser notifications)
	LastUserMessage      string `json:"last_user_message,omitempty"`      // plain-text preview of the most recent user message (completed only)
	LastUserHasFiles     bool   `json:"last_user_has_files,omitempty"`    // whether that user message carried file attachments (completed only)
	SessionTitle         string `json:"session_title,omitempty"`
	AgentID              string `json:"agent_id,omitempty"` // agent that ran the session (completed only)
	ProjectPath          string `json:"project_path,omitempty"`
	// The waiting card (card_pending / card_resolved only): its id, the title
	// the notification shows, and the one-line detail under it.
	CardID     string `json:"card_id,omitempty"`
	CardTitle  string `json:"card_title,omitempty"`
	CardDetail string `json:"card_detail,omitempty"`
	// WorkflowNode is the workflow NODE the card is waiting on, when the card
	// belongs to a workflow run (the card is registered on the run session, so
	// SessionID alone cannot name the node). A notification click then lands on
	// that node's view instead of the run overview. Omitted for every other
	// card (single chat, group, task).
	WorkflowNode *WorkflowNodeRef `json:"workflow_node,omitempty"`
	// MessageID is the chat_history id of the assistant message the
	// ResponsePreview was taken from (completed only; 0 when none qualified).
	// A notification click deep-links to this exact message rather than only
	// opening the session at its bottom — the preview walk skips messages with
	// no text, so "the newest assistant row" is not always the one described.
	MessageID int64 `json:"message_id,omitempty"`
}

// WorkflowNodeRef names the workflow node a card is waiting on: the run session
// the card is registered on, the node inside it, and that node's own session
// (the hidden workflow_node row, where the turn is running). It lets a
// notification click open the node's view directly.
type WorkflowNodeRef struct {
	RunSessionID string `json:"run_session_id"`
	NodeID       string `json:"node_id"`
	NodeName     string `json:"node_name,omitempty"`
	ExecID       string `json:"exec_id,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
}

// CardUpdateData is the data payload for "card_update" events: one answerable
// card changed state (settled / expired / cancelled). Clients refresh the
// block's state and, for a dialog card, open or close the overlay.
type CardUpdateData struct {
	SessionID string             `json:"session_id"`
	CardID    string             `json:"card_id"`
	Tag       string             `json:"tag,omitempty"`
	Title     string             `json:"title,omitempty"`
	State     string             `json:"state"` // settled | expired | cancelled
	Answers   []model.CardAnswer `json:"answers,omitempty"`
}

// SessionTitleUpdateData is the data payload for "session_title_update" events.
// Emitted when a session's title changes outside the normal rename flow — today
// the automatic AI rename. The rename endpoint does not use it (the client that
// renamed already knows); this event exists so OTHER clients' open chat header
// and session list converge.
type SessionTitleUpdateData struct {
	SessionID   string `json:"session_id"`
	Title       string `json:"title"`
	ProjectPath string `json:"project_path,omitempty"`
}

// SessionRemovedData is the data payload for "session_removed" events.
//
// Emitted when a session leaves the visible list — archived or destroyed — so
// that clients which did NOT initiate the change drop the row and, if they have
// that session open, leave it. The archiving/destroying client does not need it
// (its own response carries the outcome); it exists for every other device.
type SessionRemovedData struct {
	SessionID string `json:"session_id"`
	// ProjectPath is the owning project ("", when the row was already gone).
	// Receivers use it to distinguish "my open session is gone" from "some other
	// project lost a row", since the event is broadcast to every client.
	ProjectPath string `json:"project_path,omitempty"`
	// ReplacementSessionID is the session created BECAUSE this removal left the
	// project empty ("" when the project still has sessions).
	//
	// It exists so that no receiver has to invent a replacement. A project
	// always keeps at least one session, and this is the one the server made:
	// "leave the removed session" becomes "switch to ReplacementSessionID", one
	// decision taken once on the server instead of once per client. Receivers
	// that get "" and still find nothing left may create a session themselves,
	// but that only happens if this backfill failed.
	ReplacementSessionID string `json:"replacement_session_id,omitempty"`
}

// TaskUpdateData is the data payload for "task_update" events.
type TaskUpdateData struct {
	TaskID               string `json:"task_id"`
	Status               string `json:"status"` // "running", "completed", "failed"
	ExecutionID          string `json:"execution_id,omitempty"`
	SessionID            string `json:"session_id,omitempty"`
	ProjectPath          string `json:"project_path,omitempty"`
	SessionTitle         string `json:"session_title,omitempty"`          // task name for push notification
	AgentID              string `json:"agent_id,omitempty"`               // agent that ran the execution (completed only)
	ResponsePreview      string `json:"response_preview,omitempty"`       // preview with Markdown (for DingTalk)
	ResponsePreviewPlain string `json:"response_preview_plain,omitempty"` // Markdown-stripped preview (for Android/browser notifications)
	LastUserMessage      string `json:"last_user_message,omitempty"`      // plain-text preview of the most recent user message (completed only)
	LastUserHasFiles     bool   `json:"last_user_has_files,omitempty"`    // whether that user message carried file attachments (completed only)
	// MessageID is the chat_history id of the assistant message the
	// ResponsePreview was taken from (terminal statuses only; 0 when none
	// qualified). Same deep-link purpose as SessionUpdateData.MessageID.
	MessageID int64 `json:"message_id,omitempty"`
}

// ChatStreamData wraps a chat streaming event for WS delivery.
type ChatStreamData struct {
	SessionID string `json:"session_id"`
	EventType string `json:"event_type"` // "content", "thinking", "tool_use", etc.
	Payload   any    `json:"payload"`
	// MessageID is the chat_history row id this event belongs to, stamped on
	// every event of a turn (0/absent when the event has no owning row). It is
	// a SIBLING of payload, not inside it, so every event type carries it
	// uniformly without each payload builder knowing about it. The frontend
	// uses it to route content/thinking/tool events to the correct bubble when
	// several streams run concurrently on one timeline (parallel group
	// speaking); it falls back to single-stream resolution when absent.
	MessageID int64 `json:"message_id,omitempty"`
	// StreamSeq is the event's place in this session's stream (ai.StreamEvent.
	// StreamSeq). A sibling of payload for the same reason as MessageID: every
	// event type carries it, including the internal ones whose payload is empty.
	// The client notices a missing stretch from it (a gap between two received
	// events) and fetches history instead of rendering a reply whose middle is
	// silently absent. Subscribe-time recovery events (state / replayed
	// user_message / replayed stream_start) carry no StreamSeq: they are not
	// part of the producing turn's stream and must not participate in the gap
	// check.
	StreamSeq int64 `json:"stream_seq,omitempty"`
}

// MeetingEventData is the data payload for "live_event" events: one thing that
// happened in a running meeting — a viewer asked for remote control, someone
// joined, a member started sharing, or the minutes finished.
//
// It carries the FINISHED wording (Title + Body), like usage_meter_update: the
// producer is a background job or a socket handler with no request in scope, so
// it localizes from the configured UI language once, and every client renders
// the same text. That keeps the notification-center row (which stores Body) and
// the OS notification from drifting.
//
// Deliberately NOT persisted to pending_events: a meeting event is only
// meaningful while the meeting is alive, and the room dies with the publisher's
// socket. The durable copy is the notification-center row.
type MeetingEventData struct {
	Token     string `json:"token"`
	EventType string `json:"event_type"` // "control_request" | "viewer_joined" | "screen_share" | "minutes_ready" | "minutes_failed"
	Title     string `json:"title"`      // meeting title
	Body      string `json:"body"`       // one sentence, already localized
	ViewerID  string `json:"viewer_id,omitempty"`
	// ViewerName is who did it. Empty for the minutes events, which have no
	// actor — the body already reads as a statement about the meeting.
	ViewerName  string `json:"viewer_name,omitempty"`
	ProjectPath string `json:"project_path,omitempty"`
}

// MailEventData is the data payload for "mail_event" events: new inbox mail
// arrived during a sync pass.
//
// Like MeetingEventData and the usage-meter payload it carries the FINISHED
// wording (Title + Body): the producer is a background sync goroutine with no
// request in scope, so it localizes once in the configured UI language and every
// client renders the same text. That also keeps the notification-center row
// (which stores Body) and the OS notification from drifting.
//
// MailMessageID is the cached mail_messages row the click opens. The panel
// fetches it by id, so the message does not have to be on the folder's loaded
// page. Count is the number of new messages this pass batched into one event
// (1 for the common case).
type MailEventData struct {
	Title         string `json:"title"`
	Body          string `json:"body"`
	MailMessageID int64  `json:"mail_message_id"`
	AccountID     int64  `json:"account_id,omitempty"`
	Count         int    `json:"count,omitempty"`
}

// ChatRecommendationData is the data payload for "chat_recommendation" events.
type ChatRecommendationData struct {
	SessionID      string `json:"session_id"`
	ProjectPath    string `json:"project_path,omitempty"`
	MessageID      int64  `json:"message_id"`     // assistant message the recommendation was generated for
	Recommendation string `json:"recommendation"` // concise next-step suggestion to auto-fill / show
}
