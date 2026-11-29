//nolint:goconst // role/status strings are domain constants
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"clawbench/internal/store"

	"clawbench/internal/ai"
	"clawbench/internal/askquestion"
	"clawbench/internal/model"
	"clawbench/internal/push/dingtalk"
	"clawbench/internal/push/feishu"
	"clawbench/internal/push/wechat"
	"clawbench/internal/summarize"
	"clawbench/internal/ws"
)

// Active session tracking lives in session_runner.go's registry: one entry per
// running session, holding both the running state and the cancel func so the two
// can never disagree. See that file for why the containers were merged.
//
// sessionCancelReasons stays separate: it records WHY a turn ended and is read
// by the executor (a different subsystem) after the runner is gone, so it cannot
// live on the runner without threading it across that boundary.
var (
	sessionCancelReasons sync.Map // map[string]string — "user", "disconnect"
	// terminalPushDone tracks whether a terminal push notification has already been
	// claimed for a session. Guarded via LoadOrStore so only one of the done/cancel
	// race paths can send a push; cleared when a new run starts (TrySetSessionRunning).
	terminalPushDone sync.Map // map[string]struct{}
)

// responsePreviewMaxRunes is an alias for model.ResponsePreviewMaxRunes for local use.
const responsePreviewMaxRunes = model.ResponsePreviewMaxRunes

// previewAssistantContentLimit caps how many most-recent assistant messages are
// loaded when extracting a response preview. A preview only needs the latest few
// replies; 20 is far beyond any realistic "last text block" lookback while
// bounding memory on very long sessions with large tool outputs.
const previewAssistantContentLimit = 20

// EmitSessionEvent broadcasts a session_update event to connected clients.
// toolName and toolInput are optional and only used for "permission_pending" status.
func EmitSessionEvent(sessionID, status string, hasNewMessages bool, toolNameAndInput ...string) {
	emitSessionEvent(sessionID, status, hasNewMessages, true, true, toolNameAndInput...)
}

// EmitSessionEventWSOnly broadcasts a session_update event to connected clients
// WITHOUT producing a push notification or storing a pending push event. Used by
// the terminal-completion path: normal completion already sends its own push via
// EmitSessionPushNotification, but still needs the global WS broadcast so every
// client (including ones that missed the stream-level "done" event) can clear the
// session's running flag.
func EmitSessionEventWSOnly(sessionID, status string, hasNewMessages bool) {
	emitSessionEvent(sessionID, status, hasNewMessages, false, true)
}

// emitSessionEvent is EmitSessionEvent with explicit push/broadcast control.
// Callers that manage their own terminal-push guard (e.g. CancelSession) pass
// pushEnabled based on whether they won the guard, so a duplicate "cancelled" push
// is avoided. wsBroadcastEnabled additionally gates the live WS broadcast (the
// replay/pending-event buffer path is unaffected — it is only used when pushEnabled
// is true). CancelSession turns the broadcast OFF when it loses the terminal guard
// (the goroutine already broadcast "completed"), so clients never see a stale
// "cancelled" overwriting a terminal "completed".
func emitSessionEvent(sessionID, status string, hasNewMessages bool, pushEnabled bool, wsBroadcastEnabled bool, toolNameAndInput ...string) {
	mgr := ws.GetManager()

	// The notification record must happen even with no manager to broadcast to
	// (mirroring emitTaskEvent, where the record likewise sits above its
	// mgr == nil early return). It does need the DB, though: the payload build
	// reads session rows. Recording is best-effort, so without a DB we simply
	// skip it rather than dereferencing a nil handle.
	canRecord := pushEnabled && store.ReadDBReady()

	// Nothing to do at all if we can neither record nor broadcast.
	if mgr == nil && !canRecord {
		return
	}

	// One event id for the record AND the broadcast/pending event, so a
	// re-emitted terminal event is deduped by the notifications table's UNIQUE
	// event_id (the same identity pending_events uses).
	eventID := ws.GenerateEventID()
	data := buildSessionEventData(sessionID, status, hasNewMessages, toolNameAndInput...)
	responsePreviewRaw := data.ResponsePreview

	// Notification-center log. Gated on pushEnabled only, so the WS-only echo
	// path (EmitSessionEventWSOnly) does not log a second row for a completion
	// the terminal path already recorded. Independent of the push_mode /
	// subscription gates further down: those decide whether to PUSH, this
	// decides whether to RECORD.
	if canRecord {
		RecordSessionNotification(eventID, sessionID, status, data)
	}

	if mgr == nil {
		return
	}

	msg := ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		ID:    eventID,
		Event: "session_update",
		Data:  data,
	}
	// Write-ahead: persist before broadcast so event log has no gaps.
	// Skip when push_mode is "disabled" — no notifications desired.
	// When pushEnabled is false (a terminal state already reported elsewhere, e.g.
	// the goroutine pushed "completed" before CancelSession ran), neither the
	// notifiable pending event nor a push is produced — only the live WS broadcast.
	if model.ConfigInstance.PushMode != model.PushModeDisabled && pushEnabled {
		StoreNotifiableEvent(msg)
	}
	if wsBroadcastEnabled {
		mgr.BroadcastEvent(msg)
	}

	if !pushEnabled {
		return
	}

	pushSessionEvent(sessionID, status, msg, data, responsePreviewRaw)
}

// buildSessionEventData assembles the session_update payload shared by the
// notification record and the WS broadcast. Extracted so the two cannot drift
// and so the record can be built without a WS manager in scope.
func buildSessionEventData(sessionID, status string, hasNewMessages bool, toolNameAndInput ...string) *ws.SessionUpdateData {
	data := &ws.SessionUpdateData{
		SessionID:      sessionID,
		Status:         status,
		HasNewMessages: hasNewMessages,
	}

	// Include session title and project path for push notifications
	if title, err := GetSessionTitle(sessionID); err == nil && title != "" {
		data.SessionTitle = title
	}

	if status == "completed" {
		// Include response preview for the completion popover (full, untruncated —
		// the frontend scrolls it). The plain-text variant stays truncated for
		// push notifications.
		responsePreviewRaw, messageID := getSessionResponsePreviewRawWithMessageID(sessionID)
		data.ResponsePreview = responsePreviewRaw
		data.MessageID = messageID
		if responsePreviewRaw != "" {
			data.ResponsePreviewPlain = truncatePreview(summarize.StripMarkdown(responsePreviewRaw))
		}
		// Include the last user message so clients can show it alongside the reply
		data.LastUserMessage, data.LastUserHasFiles = GetLastUserMessageMeta(context.Background(), sessionID)
		// Include the agent so clients can render the backend icon
		data.AgentID = GetSessionAgentID(sessionID)
	}

	// Include toolName and toolInput for permission_pending events
	if status == "permission_pending" && len(toolNameAndInput) > 0 {
		data.ToolName = toolNameAndInput[0]
		if len(toolNameAndInput) > 1 {
			data.ToolInput = toolNameAndInput[1]
		}
	}

	data.ProjectPath = GetSessionProjectPath(sessionID)
	return data
}

// pushSessionEvent sends the DingTalk/Feishu push for a session event. Pass the
// raw (untruncated) preview — DingTalk/Feishu packages apply their own limit.
// If the push succeeds, the pending event is removed to avoid a duplicate
// Android notification when the app comes back online.
func pushSessionEvent(sessionID, status string, msg ws.ServerMessage, data *ws.SessionUpdateData, responsePreviewRaw string) {
	if dingtalk.IsStarted() && dingtalk.PushSessionEvent(sessionID, status, data.SessionTitle, responsePreviewRaw, data.ProjectPath, data.ToolName, data.ToolInput) {
		_ = DeletePendingEvent(msg.ID)
	} else if feishu.IsStarted() && feishu.PushSessionEvent(sessionID, status, data.SessionTitle, responsePreviewRaw, data.ProjectPath, data.ToolName, data.ToolInput) {
		_ = DeletePendingEvent(msg.ID)
	} else if wechat.IsStarted() && wechat.PushSessionEvent(sessionID, status, data.SessionTitle, responsePreviewRaw, data.ProjectPath, data.ToolName, data.ToolInput) {
		_ = DeletePendingEvent(msg.ID)
	}
}

// EmitSessionPushNotification sends DingTalk/Feishu push for a session terminal event.
// Extracted from EmitSessionEvent so markDoneAndSendFinal can also trigger push
// without going through the full EmitSessionEvent path (which broadcasts WS events).
// Also stores a pending_event for Android offline replay (like EmitSessionEvent does),
// and deletes it if push succeeds.
// Returns true when this call won the terminal guard and actually issued a push
// (the first terminal state for the session), false when a terminal state was
// already claimed — callers that must also broadcast a terminal session_update
// (e.g. "completed") can use this to suppress a contradictory broadcast.
func EmitSessionPushNotification(sessionID, status string) bool {
	// Only the first terminal state to arrive sends a push. Guards against the
	// race where CancelSession already pushed "cancelled" but the goroutine then
	// completes and would otherwise push "completed".
	if !markTerminalPushDone(sessionID) {
		return false
	}
	pushSessionTerminal(sessionID, status)
	return true
}

// EmitTurnTerminal closes one interactive turn for a caller that runs RunTurn
// itself instead of going through the chat WebSocket handler.
//
// runTurn deliberately does NOT send a terminal event — each entry point owns
// its own wording — so every caller must repeat the same three steps, and a
// caller that forgets them leaves the turn invisible to every client: the
// assistant bubble streams forever (nothing tells the frontend the turn ended),
// no IM completion push goes out, and other devices keep showing the session as
// running because the "completed" broadcast never happens.
//
// The push and the broadcast are gated on winning the once-per-run guard, so a
// concurrent cancel that already announced "cancelled" cannot be contradicted
// (ISS-247).
func EmitTurnTerminal(sessionID string) {
	ws.EmitToSession(sessionID, ai.StreamEvent{Type: eventTypeDone})
	if EmitSessionPushNotification(sessionID, statusCompleted) {
		EmitSessionEventWSOnly(sessionID, statusCompleted, false)
	}
}

// EmitTurnAnsweredNotification pushes a completion notification for ONE turn of
// a multi-message drain, without claiming the once-per-run terminal guard.
//
// Why it exists: the drain loop emits its terminal `done` only when the WHOLE
// queue is finished, so a user with several queued messages was notified once —
// after the last one — instead of once per answer. Each intermediate answer is
// its own completed turn and deserves its own push.
//
// SINGLE CHAT ONLY. Do not wire this into a group run: a group turn runs many
// members and can take minutes, so per-message pushes fire while the discussion
// is still in flight, and what the user is owed there is a TURN, not an answer.
// Groups notify exactly once per run from the terminal `done` (see
// RunGroupDrainLoop's OnTurnAnswered note). This was tried and reverted.
//
// Deliberately NOT the guarded path: the terminal guard permits exactly one push
// per run, so calling it here would let the FIRST turn consume the slot and
// silence the real terminal push, losing the last answer's notification. The
// last turn therefore keeps going through EmitSessionPushNotification, and N
// messages produce exactly N notifications.
//
// Only the push/pending-event side effects happen here. No terminal
// session_update is broadcast: clients treat "completed" as the end of the run
// and tear the live stream down (useChatSession), which would abort the very
// turns still queued behind this one.
func EmitTurnAnsweredNotification(sessionID string) {
	pushSessionTerminal(sessionID, statusCompleted)
}

// pushSessionTerminal performs the shared body of a completion notification:
// build the payload, write-ahead the pending event for offline clients, and
// push to DingTalk/Feishu (deleting the pending event when the push lands, so
// the Android replay does not notify the same answer twice).
func pushSessionTerminal(sessionID, status string) {
	title, err := GetSessionTitle(sessionID)
	if err != nil {
		title = ""
	}
	projectPath := GetSessionProjectPath(sessionID)
	var responsePreviewRaw string
	var messageID int64
	if status == statusCompleted {
		responsePreviewRaw, messageID = getSessionResponsePreviewRawWithMessageID(sessionID)
	}

	// One event id shared by the record and the pending event, so a re-emitted
	// terminal event is deduped by the notifications table's UNIQUE event_id —
	// the same identity pending_events uses.
	eventID := ws.GenerateEventID()

	// Notification-center log, recorded unconditionally (NOT inside the
	// push_mode block below). This is the terminal completion path for both
	// normal runs (markDoneAndSendFinal → EmitSessionPushNotification) and each
	// answered turn of a drain (EmitTurnAnsweredNotification), so it is the one
	// place that sees every terminal completion exactly once — the guarded
	// caller guarantees it runs at most once per run.
	{
		data := &ws.SessionUpdateData{
			SessionID:       sessionID,
			Status:          status,
			SessionTitle:    title,
			ProjectPath:     projectPath,
			ResponsePreview: truncatePreview(responsePreviewRaw),
			MessageID:       messageID,
		}
		if responsePreviewRaw != "" {
			data.ResponsePreviewPlain = truncatePreview(summarize.StripMarkdown(responsePreviewRaw))
		}
		RecordSessionNotification(eventID, sessionID, status, data)
	}

	// Store pending event for Android offline replay (mirrors EmitSessionEvent's
	// write-ahead logic). Skip when push_mode is "disabled".
	if model.ConfigInstance.PushMode != model.PushModeDisabled {
		data := &ws.SessionUpdateData{
			SessionID:       sessionID,
			Status:          status,
			HasNewMessages:  true,
			SessionTitle:    title,
			ProjectPath:     projectPath,
			ResponsePreview: truncatePreview(responsePreviewRaw),
			MessageID:       messageID,
		}
		if responsePreviewRaw != "" {
			data.ResponsePreviewPlain = truncatePreview(summarize.StripMarkdown(responsePreviewRaw))
		}
		msg := ws.ServerMessage{
			Type:  ws.MessageTypeEvent,
			ID:    eventID,
			Event: "session_update",
			Data:  data,
		}
		StoreNotifiableEvent(msg)

		if dingtalk.IsStarted() && dingtalk.PushSessionEvent(sessionID, status, title, responsePreviewRaw, projectPath, "", "") {
			_ = DeletePendingEvent(msg.ID)
		} else if feishu.IsStarted() && feishu.PushSessionEvent(sessionID, status, title, responsePreviewRaw, projectPath, "", "") {
			_ = DeletePendingEvent(msg.ID)
		} else if wechat.IsStarted() && wechat.PushSessionEvent(sessionID, status, title, responsePreviewRaw, projectPath, "", "") {
			_ = DeletePendingEvent(msg.ID)
		}
	}

	// Usage meter: a completed turn is the moment new usage lands in the ledger,
	// so this is the earliest point the over-plan threshold can be crossed.
	// Asynchronous and best-effort: it runs an aggregate query, and a terminal
	// notification must not wait on it. CheckUsageMeter throttles itself, so a
	// drain that completes several turns in a row does not run one query each.
	if status == statusCompleted {
		go CheckUsageMeter(context.Background())
	}
}

// markTerminalPushDone atomically claims the single terminal push slot for a session.
// Returns true if this call is the first to claim it (caller should send the push),
// false if a push was already claimed. Prevents the done/cancel race from sending two
// contradictory terminal notifications.
func markTerminalPushDone(sessionID string) bool {
	_, loaded := terminalPushDone.LoadOrStore(sessionID, struct{}{})
	return !loaded
}

// getSessionResponsePreview returns a preview of the AI's final reply text.
// It extracts text from after the last tool_use block in the last assistant
// message, since the final text block(s) contain the AI's actual answer
// rather than intermediate reasoning or tool-call commentary.
func getSessionResponsePreview(sessionID string) string {
	return truncatePreview(getSessionResponsePreviewRaw(sessionID))
}

// getSessionResponsePreviewRaw returns the un-truncated preview text.// Used when both Markdown and plain-text previews are needed, so that
// StripMarkdown operates on the full text before each variant is truncated.
func getSessionResponsePreviewRaw(sessionID string) string {
	preview, _ := getSessionResponsePreviewRawWithMessageID(sessionID)
	return preview
}

// getSessionResponsePreviewRawWithMessageID returns the preview AND the
// chat_history id of the message it was taken from (0 when nothing qualified).
//
// The id is what lets a notification click land on the message the user was
// told about instead of merely the bottom of the session: the walk below skips
// messages that yield no text, so "the newest assistant row" is not necessarily
// the row the preview describes.
func getSessionResponsePreviewRawWithMessageID(sessionID string) (string, int64) {
	// Read raw assistant contents directly from chat_history. GetMessagesBySessionID
	// cannot be used here: enrichMessagesWithSummaries strips heavy content from
	// summarized non-streaming assistant messages (summarizeContentForView replaces
	// blocks with an empty array), which would make every push preview empty once
	// a reading summary exists for the last message.
	// Contents are newest-first; walk forward to find the most recent message
	// that yields a preview.
	contents, err := GetAssistantRawContentsWithIDs(sessionID)
	if err != nil {
		slog.Debug("session_event: failed to get messages for preview", "session_id", sessionID, "error", err)
		return "", 0
	}
	for _, row := range contents {
		var content struct {
			Blocks []model.ContentBlock `json:"blocks"`
		}
		if err := json.Unmarshal([]byte(row.Content), &content); err != nil {
			continue
		}
		if preview := extractPreviewFromBlocksRaw(sessionID, content.Blocks); preview != "" {
			return preview, row.ID
		}
	}
	return "", 0
}

// extractPreviewFromBlocksRaw returns the un-truncated preview from content blocks.
// Applies the session's group-chat protocol policy (see AssistantConclusion).
func extractPreviewFromBlocksRaw(sessionID string, blocks []model.ContentBlock) string {
	return AssistantConclusion(sessionID, blocks)
}

// truncatePreview truncates text to responsePreviewMaxRunes with ellipsis if needed.
func truncatePreview(text string) string {
	if text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) > responsePreviewMaxRunes {
		return string([]rune(text)[:responsePreviewMaxRunes]) + "…"
	}
	return text
}

// GetLastUserMessagePlain returns the plain-text content of the most recent
// non-streaming user message in a session. Used to include a "last user message"
// line in completion popovers/notifications alongside the AI's response preview.
// Returns "" when no such message exists.
func GetLastUserMessagePlain(ctx context.Context, sessionID string) string {
	plain, _ := GetLastUserMessageMeta(ctx, sessionID)
	return plain
}

// GetLastUserMessageMeta returns the plain-text content of the most recent
// non-streaming user message in a session together with whether that message
// carried file attachments (chat_history.files non-empty).
// Used to render an "attachment" chip next to the quoted user message in
// completion popovers without leaking which files were attached.
//
// The returned text is a single-line preview: newlines from multi-block
// content (ExtractPlainText joins text blocks with "\n\n") and runs of
// whitespace are collapsed into single spaces, so the quoted message reads
// as flowing text instead of unexpectedly breaking into multiple lines.
func GetLastUserMessageMeta(ctx context.Context, sessionID string) (plain string, hasFiles bool) {
	if !store.ReadDBReady() || sessionID == "" {
		return "", false
	}
	var content string
	var files string
	err := store.ReadDB().QueryRowContext(
		ctx,
		"SELECT content, COALESCE(files, '') FROM chat_history WHERE session_id = ? AND role = 'user' AND streaming = 0 ORDER BY id DESC LIMIT 1",
		sessionID,
	).Scan(&content, &files)
	if err != nil {
		// sql.ErrNoRows → no user message yet; other errors → treat as unavailable
		return "", false
	}
	// Any non-empty files column value means attachments were present. The column
	// holds a JSON array ("[...]") when attachments exist, so a bare "[]" / ""
	// both count as no attachments.
	hasFiles = files != "" && files != "[]" && files != jsonNull
	plain = collapseToSingleLine(ExtractPlainText(content))
	if plain != "" {
		plain = truncatePreview(plain)
	}
	return plain, hasFiles
}

// collapseToSingleLine normalizes any run of whitespace (including newlines
// inserted by multi-block joins, tabs, and double spaces) into a single space,
// returning a single flowing line.
func collapseToSingleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// IsSessionRunning checks if a session is currently running.
//
// "Running" is derived from the runner registry, so a true result guarantees a
// live cancel func exists for the session. That invariant is what lets
// CancelSession work without a force-clear fallback.
//
// A var, not a func, so handler tests can exercise "the session is producing"
// guards (e.g. the move-to-project refusal) without spawning a real turn.
var IsSessionRunning = isRunnerRegistered

// GetRunningSessionIDs returns all currently running session IDs in a single call.
// This avoids N separate mutex acquisitions when checking running state for multiple sessions.
func GetRunningSessionIDs() []string {
	return runningRunnerIDs()
}

// SetSessionRunning sets the running state for a session.
// If skipEvent is true, the session_update event is suppressed (used by CancelSession
// which emits its own "cancelled" event and should not also emit "completed").
//
// running=true registers a runner for a session whose execution the caller owns
// (the scheduler). running=false retires the runner and cancels its context.
func SetSessionRunning(sessionID string, running bool, skipEvent ...bool) {
	if running {
		// Register a placeholder runner so IsSessionRunning reports true and the
		// ACP idle sweep leaves the connection alone. The scheduler's own
		// execution is adopted separately (RegisterExternalExecution) so that a
		// cancel can reach it.
		registryMu.Lock()
		if _, ok := registry[sessionID]; !ok {
			c, cancel := context.WithCancel(context.Background())
			registry[sessionID] = &sessionRunner{sessionID: sessionID, ctx: c, cancel: cancel}
		}
		registryMu.Unlock()
	} else {
		// Remove the entry WITHOUT cancelling: this call means "the session is no
		// longer running", not "stop it". Callers reach here from abort branches
		// that still have work to do (emitting terminal events, updating task
		// rows), so cancelling their context would cut that work off. The
		// execution goroutine cancels its own context via FinishSessionRun.
		removeRunner(sessionID)
	}

	// Note: orphan finalization is NOT triggered here automatically.
	// It must be called explicitly from paths where FinalizeStreamingMessage
	// is known to have failed or will not be called. See FinalizeOrphanedMessages.

	// Emit event unless caller explicitly skips (e.g. CancelSession sends its own event)
	if len(skipEvent) == 0 || !skipEvent[0] {
		if !running {
			EmitSessionEvent(sessionID, "completed", true)
		} else {
			EmitSessionEvent(sessionID, "running", false)
		}
	}
}

// finalizeOrphanedStreamingMessages checks for and finalizes any streaming=1
// assistant messages left behind for a session (e.g. due to SQLITE_BUSY failures).
// cancelReason is captured at the time SetSessionRunning(false) is called to avoid
// a race with GetAndClearCancelReason in buildResult clearing the value first.
func finalizeOrphanedStreamingMessages(sessionID string, cancelReason string) {
	if !store.DBReady() || !store.ReadDBReady() {
		return
	}
	// Find streaming=1 messages for this session
	rows, err := store.ReadDB().Query(
		"SELECT id, content FROM chat_history WHERE session_id = ? AND role = 'assistant' AND streaming = 1",
		sessionID,
	)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	type orphanMsg struct {
		id      int64
		content string
	}
	var orphans []orphanMsg
	for rows.Next() {
		var m orphanMsg
		if err := rows.Scan(&m.id, &m.content); err != nil {
			continue
		}
		orphans = append(orphans, m)
	}
	if err := rows.Err(); err != nil {
		slog.Warn("failed to iterate orphaned streaming messages", "session_id", sessionID, "error", err)
	}

	for _, m := range orphans {
		// ISS-252: persist any still-unslimmed thinking text into chat_thinking
		// BEFORE marking the message cancelled. The normal finalize path calls
		// persistThinkingToDB (slims thinking out of content into chat_thinking
		// and leaves a think_id marker the frontend lazy-loads). An orphaned
		// streaming row skipped Finalize entirely, so without this the thinking
		// text stays buried in content (or is lost if it was never flushed) and
		// the frontend has no think_id marker to load it from. persistThinkingToDB
		// is idempotent: already-slimmed blocks (think_id present, no text) and
		// content without thinking blocks are returned unchanged.
		slimContent := persistThinkingToDB(m.content, m.id, sessionID)

		var contentMap map[string]any
		if err := json.Unmarshal([]byte(slimContent), &contentMap); err != nil {
			contentMap = map[string]any{
				"blocks":    []any{map[string]any{"type": "text", "text": m.content}},
				"cancelled": true,
			}
		} else {
			if _, ok := contentMap["cancelled"]; !ok {
				contentMap["cancelled"] = true
				// For user-initiated cancel, just mark cancelled without a warning block.
				// The frontend renders a clean "cancelled" badge — no alarming warning needed.
				if cancelReason != "user" {
					blocks, _ := contentMap["blocks"].([]any)
					blocks = append(blocks, map[string]any{
						"type":   "warning",
						"text":   "Finalization failed, AI response may be incomplete",
						"reason": "finalize_busy",
					})
					contentMap["blocks"] = blocks
				}
			}
		}
		updatedContent, _ := json.Marshal(contentMap)
		// completed_at mirrors FinalizeStreamingMessage's rule: a normal
		// finalize records when the reply landed, while a user cancel leaves it
		// NULL so the unread query falls back to created_at. The user was
		// watching the session when they cancelled, and the frontend marked it
		// read before this finalize ran — stamping the landing time would flip it
		// back to unread. See FinalizeCancelledStreamingMessage.
		completedAtSet := "completed_at = CURRENT_TIMESTAMP"
		if cancelReason == cancelReasonUser {
			completedAtSet = "completed_at = NULL"
		}
		if _, err := store.WriteExec("UPDATE chat_history SET content = ?, streaming = 0, "+completedAtSet+" WHERE id = ?", string(updatedContent), m.id); err != nil {
			slog.Error("failed to finalize orphaned streaming message on session stop",
				slog.Int64("id", m.id),
				slog.String("session", sessionID),
				slog.String("err", err.Error()))
		} else {
			slog.Info("finalized orphaned streaming message on session stop",
				slog.Int64("id", m.id),
				slog.String("session", sessionID))
		}
	}
}

// FinalizeOrphanedMessages finalizes any streaming=1 assistant messages left behind
// for a session. This should only be called from code paths where
// FinalizeStreamingMessage is known to have failed (e.g. SQLITE_BUSY) or will
// not be called (e.g. scheduler cancel/crash, ForceCancelSession).
// cancelReason controls the warning block: "user" suppresses it (clean cancel),
// "" or "disconnect" adds a warning.
func FinalizeOrphanedMessages(sessionID string, cancelReason string) {
	finalizeOrphanedStreamingMessages(sessionID, cancelReason)
}

// TrySetSessionRunning claims a session for execution.
// Returns true if the caller created the runner (the session was idle) and must
// therefore start the execution goroutine. Returns false if a runner already
// exists — it has been woken, and its own loop will pick the work up.
// Emits a "running" session_update event on success.
func TrySetSessionRunning(sessionID string) bool {
	_, created := tryClaimSessionRun(sessionID)
	return created
}

// TryClaimSessionRun claims a session and returns the execution context in the
// same atomic step.
//
// Callers that will run the work themselves MUST use this instead of
// TrySetSessionRunning followed by a separate context lookup: the lookup can
// find nothing if a cancel lands in between, and by then the caller may have
// already consumed the message row — losing it, because the reaper only scans
// rows that are still queued. Returning the context with the claim removes the
// window entirely.
func TryClaimSessionRun(sessionID string) (ctx context.Context, created bool) {
	ctx, created = tryClaimSessionRun(sessionID)
	return ctx, created
}

func tryClaimSessionRun(sessionID string) (ctx context.Context, created bool) {
	ctx, created = submitRunner(sessionID)
	if !created {
		return ctx, false
	}

	// Reset the terminal-push guard so a new run of the same session can push again.
	terminalPushDone.Delete(sessionID)

	// Emit event so frontends know the session started running
	EmitSessionEvent(sessionID, "running", false)

	return ctx, true
}

// RegisterSessionCancel makes a caller-owned execution cancellable by recording
// its cancel func on the session's registry entry.
//
// This is the low-level primitive used by callers that create their own context
// (the interactive handler and the scheduler's execution goroutine). It only
// ever installs a real cancel func, so it cannot create the old "running with
// nothing to cancel" state.
func RegisterSessionCancel(sessionID string, cancel context.CancelFunc) {
	registryMu.Lock()
	if r, ok := registry[sessionID]; ok {
		r.cancel = cancel
	} else {
		// No runner yet: register one so running and cancellable stay in step.
		// The context is unknown here, so derive one tied to the cancel func —
		// callers that need the context itself use SubmitSessionRun.
		registry[sessionID] = &sessionRunner{sessionID: sessionID, cancel: cancel}
	}
	registryMu.Unlock()
}

// UnregisterSessionCancel clears a session's registry entry without cancelling
// it. Used by paths that are already winding the execution down and only need to
// stop advertising the session as running.
func UnregisterSessionCancel(sessionID string) {
	removeRunner(sessionID)
}

// sessionTurn is one running turn's registration. The id makes it addressable:
// an interrupt must prove it is stopping the SAME turn the caller observed, or
// it could kill a turn that started in between (see
// InterruptSessionTurnIfCurrent).
//
// The registration lives on the session's runner entry (sessionRunner.turn)
// rather than in its own map, so "which turn is running" and "is this session
// running" cannot disagree.
type sessionTurn struct {
	id     uint64
	cancel context.CancelFunc
}

// turnSeq hands out the turn ids. Monotonic, never reused.
var turnSeq atomic.Uint64

// RegisterSessionTurnCancel records the cancel func for the turn about to run
// and returns its id. Overwrites any previous turn's entry (only one turn runs
// at a time).
func RegisterSessionTurnCancel(sessionID string, cancel context.CancelFunc) uint64 {
	id := turnSeq.Add(1)
	registryMu.Lock()
	if r, ok := registry[sessionID]; ok {
		r.turn = &sessionTurn{id: id, cancel: cancel}
	}
	// No runner means no execution to interrupt. Creating a runner here would
	// register a session whose ctx/cancel are nil: IsSessionRunning would report
	// true, runnerContext would return nil, and CancelSession would take its
	// nil-cancel defensive branch. The turn registration is only meaningful
	// alongside a live runner, which every production caller already has.
	registryMu.Unlock()
	return id
}

// UnregisterSessionTurnCancel clears the current turn's cancel func. Called
// when the turn ends, so a later interrupt cannot cancel a finished turn.
func UnregisterSessionTurnCancel(sessionID string) {
	registryMu.Lock()
	if r, ok := registry[sessionID]; ok {
		r.turn = nil
	}
	registryMu.Unlock()
}

// CurrentTurnID returns the id of the turn running right now, if any. Callers
// pair it with InterruptSessionTurnIfCurrent so their interrupt only lands on
// the turn they actually inspected.
func CurrentTurnID(sessionID string) (uint64, bool) {
	registryMu.Lock()
	defer registryMu.Unlock()
	r, ok := registry[sessionID]
	if !ok || r.turn == nil {
		return 0, false
	}
	return r.turn.id, true
}

// InterruptSessionTurnIfCurrent stops the turn identified by expectedTurnID,
// leaving the session's execution goroutine alive so its drain loop still
// delivers queued messages afterwards.
//
// This is what "interrupt and send" does: unlike CancelSession it does NOT mark
// the session not-running, does NOT clear the queue and does NOT emit a terminal
// "cancelled" event — the session simply moves on to the next queued message.
// The cancel reason is recorded so the executor finalizes the interrupted turn
// without stamping it "cancelled" (the user did not abandon the reply; they
// redirected it).
//
// The id check is what makes this safe against a check-then-act race: a caller
// reads CurrentTurnID, decides to interrupt, and by then the old turn may have
// finished and the drain loop started the NEXT queued message. Interrupting that
// one would cut off the reply to a message the user never asked to stop, so this
// only acts when the registered turn is still the one the caller saw.
//
// Returns false when no turn is registered, or the registered turn is no longer
// expectedTurnID (already finished and replaced) — the caller then reports that
// nothing was interrupted.
func InterruptSessionTurnIfCurrent(sessionID string, expectedTurnID uint64) bool {
	// Read-and-clear the turn under the registry lock: only the caller that
	// removes it wins, so two concurrent interrupts cannot both report success.
	registryMu.Lock()
	r, ok := registry[sessionID]
	if !ok || r.turn == nil || r.turn.id != expectedTurnID {
		registryMu.Unlock()
		return false
	}
	t := r.turn
	r.turn = nil
	registryMu.Unlock()

	// Do NOT overwrite a reason that is already recorded for this turn.
	//
	// sessionCancelReasons is a single slot per session, read by the executor as
	// "why did THIS turn end". A concurrent user cancel (or graceful shutdown)
	// stores "user"/"restart" for the same slot; clobbering it with "interrupt"
	// would make the drain loop keep the queue and treat a genuine cancel as a
	// redirect — the user's cancel would be swallowed and later queued messages
	// would run against a cancelled session context.
	//
	// Only claim the slot when it is empty: whoever recorded a reason first owns
	// the turn's outcome. LoadOrStore writes only if the key is absent, which is
	// exactly that check, and reports via `loaded` whether a reason already
	// existed. (Note: CompareAndSwap with a nil old value does NOT match an
	// absent key — it returns false — so it cannot be used here.)
	if _, loaded := sessionCancelReasons.LoadOrStore(sessionID, cancelReasonInterrupt); loaded {
		// A stronger reason already won. Still cancel the turn — the caller asked
		// to stop it — but leave the recorded reason alone so the executor and
		// drain loop honor the original intent (e.g. a real user cancel must
		// still clear the queue rather than being treated as a redirect).
		slog.Info("interrupt: turn already had a cancel reason; keeping it",
			"session", sessionID)
	}
	t.cancel()
	return true
}

// CancelAllSessions cancels every registered session context without clearing
// the running state or finalizing anything. Called by the graceful-shutdown
// path so every active executor's event loop exits on ctx.Done() and runs
// Finalize (streaming=0 + final content) before the DB closes. This is what
// unblocks CLI-backend streams whose process is still alive — unlike ACP
// prompts there is no per-connection promptCancel to invoke.
//
// Entries are removed after cancelling so no stale runner outlives the shutdown.
//
// The reason is recorded BEFORE cancelling (never while holding registryMu):
// each executor's buildResult reads GetAndClearCancelReason and persists the
// interrupted message with a restart warning block, which is what produces the
// frontend's "服务重启，AI 响应中断" banner.
// shuttingDown is set once the graceful-shutdown path has begun.
//
// Background workers that can START new work (the restart-resume worker) must
// check it: CancelAllSessions only cancels the runners that exist at that
// moment, so anything claimed AFTERWARDS is invisible to the drain and would run
// while the DB is being closed — leaving a fresh streaming=1 row behind and
// making the next startup resume the same session again.
//
// A dedicated flag rather than store.DBReady(): Close keeps the handle non-nil
// for the rest of the process, so DBReady() cannot answer "are we shutting
// down".
var shuttingDown atomic.Bool

// MarkShuttingDown records that graceful shutdown has begun. Called by main
// BEFORE CancelAllSessions so no worker can start new work during the drain.
func MarkShuttingDown() {
	shuttingDown.Store(true)
}

// IsShuttingDown reports whether the process has begun graceful shutdown.
func IsShuttingDown() bool {
	return shuttingDown.Load()
}

// ResetShuttingDownForTest clears the flag and returns the previous value.
//
// The flag is process-wide and one-way, so a test that sets it would otherwise
// poison every later test in the package. Test-only, mirrors the other
// *ForTest helpers in this package.
func ResetShuttingDownForTest() bool {
	return shuttingDown.Swap(false)
}

func CancelAllSessions() {
	for _, r := range allRunners() {
		sessionCancelReasons.Store(r.sessionID, cancelReasonRestart)
		if r.cancel != nil {
			r.cancel()
		}
		removeRunner(r.sessionID)
		slog.Debug("shutdown: cancelled session", slog.String("session_id", r.sessionID))
	}
}

// SetCancelReason records the cancellation reason for a session without cancelling it.
// Used by the WS handler when a client disconnects — the AI session continues running
// but the reason is stored for the session finalizer to read later.
func SetCancelReason(sessionID string, reason string) {
	sessionCancelReasons.Store(sessionID, reason)
}

// GetAndClearCancelReason returns the reason for the most recent cancellation of a session.
// Returns "user" for user-initiated cancel, "disconnect" for WS client disconnect.
// Returns "" if no reason was recorded (e.g. timeout or no cancel).
func GetAndClearCancelReason(sessionID string) string {
	val, ok := sessionCancelReasons.LoadAndDelete(sessionID)
	if !ok {
		return ""
	}
	// Safe type assertion to prevent panic if value is not a string (ISS-126)
	reason, ok := val.(string)
	if !ok {
		return ""
	}
	return reason
}

// GetCancelReason returns the cancellation reason without clearing it.
// Used by SetSessionRunning to capture the reason before launching the
// finalizeOrphanedStreamingMessages goroutine, avoiding a race with
// GetAndClearCancelReason in buildResult.
func GetCancelReason(sessionID string) string {
	val, ok := sessionCancelReasons.Load(sessionID)
	if !ok {
		return ""
	}
	reason, ok := val.(string)
	if !ok {
		return ""
	}
	return reason
}

// CancelSession cancels an ongoing AI stream for a session.
// Returns true if session was found and cancelled, or if session is already not running (idempotent).
func CancelSession(sessionID string) bool {
	began := time.Now()

	// Take the runner out of the registry atomically. Removing it is what marks
	// the session as not running, and the entry always carries a cancel func, so
	// the old "running but nothing to cancel" branch is no longer reachable.
	runner, ok := takeRunner(sessionID)
	if !ok {
		// Not running — already cancelled (idempotent).
		return true
	}
	cancel := runner.cancel
	if cancel == nil {
		// A registry entry without a cancel func should be impossible; if it
		// somehow happens, clear it rather than leave a session stuck running.
		slog.Warn("CancelSession: runner had no cancel func, cleared",
			slog.String("session_id", sessionID))
		queueIDs, _ := GetQueuedQueueIDs(sessionID)
		_ = ClearQueuedMessagesAndNotify(sessionID)
		if len(queueIDs) > 0 {
			ws.EmitToSession(sessionID, ai.StreamEvent{
				Type: eventTypeQueueCancel,
				QueueEvent: &ai.QueueEventData{
					SessionID: sessionID,
					QueueIDs:  queueIDs,
				},
			})
		}
		FinalizeOrphanedMessages(sessionID, "user")
		return true
	}

	// Cancel the Go context first so the agent process starts shutting down,
	// freeing its stdin pipe. For ACP sessions the context cancellation makes
	// the SDK's Prompt() return ctx.Err() and automatically send exactly one
	// `session/cancel` notification to the agent (see acp-go-sdk
	// ClientSideConnection.Prompt). Do NOT also call
	// ACPConnManager.CancelTurn here: doing so would send a SECOND
	// session/cancel in quick succession. CodeBuddy treats back-to-back
	// cancels as two separate user cancels and its run auto-restart can leave
	// the session in a stale "pendingCancellations" state that poisons the
	// next turn's permission gate (msg 43596: next turn spuriously resolved
	// as cancelled / outcome=CANCELLED).
	sessionCancelReasons.Store(sessionID, "user")
	// NOTE: do NOT clear queued messages here — the goroutine's RunDrainLoop
	// cancel branch collects the queueIDs, clears them and emits queue_cancel
	// itself. Clearing first would lose the queue_cancel event.
	cancel()
	// Everything past cancel() runs on the caller's goroutine (the WS read
	// loop) and must finish before the handler returns. CancelSession itself
	// does not wait for the agent, so a slow return here is pure bookkeeping —
	// emitSessionEvent stores a pending event (write mutex) and may push to
	// DingTalk/Feishu with a 15s timeout per subscriber.
	afterCancel := time.Now()

	// Claim the terminal push slot BEFORE emitting. If a concurrent terminal path
	// (the goroutine's done) already claimed it, we lose the guard — suppress the
	// "cancelled" push (which would otherwise contradict the "completed" push the
	// goroutine already sent). Losing the guard also means a terminal "completed"
	// session_update was already broadcast, so the WS "cancelled" broadcast is
	// suppressed too: broadcasting it would overwrite the client's terminal
	// "completed" state with a contradictory "cancelled" (ISS-247).
	wonPush := markTerminalPushDone(sessionID)
	emitSessionEvent(sessionID, "cancelled", false, wonPush, wonPush)

	// The runner was already removed by takeRunner above, which is what marks
	// the session not-running. No separate SetSessionRunning call is needed (and
	// calling it would cancel the context a second time).

	if elapsed := time.Since(began); elapsed >= slowCancelThreshold {
		slog.Warn("cancel: slow CancelSession",
			slog.String("session", sessionID),
			slog.Bool("won_terminal_push", wonPush),
			slog.Duration("to_cancel_call", afterCancel.Sub(began)),
			slog.Duration("emit_events", time.Since(afterCancel)),
			slog.Duration("total", elapsed))
	}

	return true
}

// ForceCancelSession cancels the AI context for a session without sending WS events.
// Used when the WS client has disconnected and we want to stop the AI goroutine
// to prevent zombie processes.
func ForceCancelSession(sessionID string) {
	runner, ok := takeRunner(sessionID)
	if !ok {
		return
	}
	sessionCancelReasons.Store(sessionID, "disconnect")
	if err := ClearQueuedMessagesAndNotify(sessionID); err != nil {
		slog.Warn("forceCancel: failed to clear queued messages",
			slog.String("session", sessionID), slog.String("error", err.Error()))
	}
	if runner.cancel != nil {
		runner.cancel()
	}
	// ISS-120: the registry entry is gone, so the session is no longer running
	// and cannot block new messages. Skip the "completed" event — this path is
	// for disconnected clients that won't see it anyway, and a stale event would
	// confuse them on reconnection.

	// ForceCancel: the AI goroutine may still be running and may or may not
	// complete FinalizeStreamingMessage. Launch orphan cleanup with a delay
	// to give the goroutine a chance to finalize normally. If Finalize
	// succeeds, streaming=0 and the orphan check is a no-op.
	go func() {
		time.Sleep(2 * time.Second)
		FinalizeOrphanedMessages(sessionID, "disconnect")
	}()
}

// triggerChatSummarization triggers summarization for every assistant message
// in a session that does not yet have a summary.
// Skipped for cancelled/disconnected sessions (those use skipEvent=true in SetSessionRunning).
// Reading summaries always extract the conclusion (no AI), matching tasks.
//
// Summarizing all (not just the last) assistant messages is important because
// queued/drained messages share the same session goroutine: when a long reply
// completes and a queued message is drained immediately, only the final reply
// used to get a summary and every intermediate reply was skipped. Summarizing
// each missing message closes that gap.
func triggerChatSummarization(ctx context.Context, sessionID string) {
	if !store.ReadDBReady() {
		return
	}
	began := time.Now()
	projectPath := GetSessionProjectPath(sessionID)
	// Use the RAW reader (no enrichment): this function summarizes every
	// unsummarized assistant message itself, so it must not go through
	// GetMessagesBySessionID, whose enrichMessagesWithSummaries spawns a
	// background backfillMissingSummaries goroutine over the SAME messages.
	// Both paths summarize via summarizeMessageOnce's shared summaryInFlight
	// guard, so the background goroutine could win the guard and the synchronous
	// save here would be skipped — a race that intermittently dropped the
	// summary (and, under test, let the goroutine write after teardown closed
	// the DB). The raw reader also keeps the real content blocks (enrichment
	// strips summarized messages), which the block-parse below needs.
	messages, err := GetMessagesBySessionIDRaw(sessionID)
	if err != nil || len(messages) == 0 {
		return
	}
	readElapsed := time.Since(began)

	lastAssistant := (*model.ChatMessage)(nil)
	summarized := 0
	for i := range messages {
		if messages[i].Role != "assistant" {
			continue
		}
		lastAssistant = &messages[i]
		blocks, err := parseMessageBlocks(messages[i].Content)
		if err != nil || len(blocks) == 0 {
			continue
		}
		if _, found := GetSummary("chat_message", messages[i].ID); found {
			continue
		}
		summarizeMessageOnce(messages[i].ID, blocks, projectPath, sessionID)
		summarized++
	}

	// This loop runs synchronously inside Finalize, on the path a user cancel
	// must complete before the UI can clear its "stopping" state. Each missing
	// summary costs a read plus a write on the shared write mutex, so a long
	// session with many unsummarized replies turns one cancel into many
	// serialized writes. Report the cost so the contribution is measurable
	// rather than inferred.
	if elapsed := time.Since(began); elapsed >= slowSummarizeThreshold {
		slog.Warn("summarize: slow",
			slog.String("session", sessionID),
			slog.Int("messages", len(messages)),
			slog.Int("summarized", summarized),
			slog.Duration("read_messages", readElapsed),
			slog.Duration("total", elapsed))
	}

	// 推荐回复: only for the last assistant message. If enabled, generate a
	// next-step recommendation from its conclusion and emit it to the frontend
	// (auto-fill/建议 chip).
	if lastAssistant == nil {
		return
	}
	// Re-read the last assistant message's raw content from DB. GetMessagesBySessionID
	// goes through enrichMessagesWithSummaries, which strips the blocks of any
	// assistant message that already has a reading summary (summarizeContentForView
	// replaces them with an empty {"blocks":[]}). Without this, the recommendation
	// silently stops firing once a reply's summary exists — every subsequent
	// lastAssistant.Content would parse to zero blocks and the len(blocks) > 0
	// guard below would skip the recommendation every time.
	if blocks, err := rawAssistantBlocks(ctx, lastAssistant.ID, lastAssistant.Content); err == nil && len(blocks) > 0 {
		// Run the recommendation in a background goroutine: RecommendNextStep makes
		// a blocking LLM call (up to the 60s internal timeout) that would otherwise
		// stall Finalize() and delay the terminal 'done' WS event by seconds. The
		// frontend keys the message meta bar AND the completion sound to that 'done'
		// event, so an inline call here makes the whole reply feel laggy after the
		// content stops streaming. It also leaves the session reporting running=true
		// and the DB message streaming=1 for the duration, which surfaces a phantom
		// "loading" placeholder when the user switches to the session meanwhile. The
		// recommendation chip is a nice-to-have and can arrive whenever the LLM
		// responds. blocks is a fresh slice parsed above — safe to hand to the goroutine.
		//
		// The session's ctx is cancelled as soon as the handler goroutine returns
		// (defer cancel() in the AI goroutine). Without stripping the cancellation
		// signal, the recommendation's LLM call — which legitimately outlives the
		// reply stream — would be aborted almost immediately, so recommendations
		// would silently never appear. The detached ctx still carries no deadline
		// of its own; triggerChatRecommendation applies its own 60s timeout.
		go triggerChatRecommendation(context.WithoutCancel(ctx), sessionID, projectPath, lastAssistant.ID, blocks)
	}
}

// rawAssistantBlocks returns the parsed ContentBlock array of an assistant
// message, preferring the raw (unmodified) content from DB over the possibly
// summary-stripped view. GetMessagesBySessionID goes through
// enrichMessagesWithSummaries, which strips the blocks of any assistant message
// that already has a reading summary (summarizeContentForView replaces them
// with an empty {"blocks":[]}). The recommendation feature needs the real
// blocks to extract the assistant's latest conclusion, so when the provided
// view content parses to zero blocks it falls back to the DB content. Returns
// an empty slice when the message is missing, still streaming, or unparsable.
func rawAssistantBlocks(ctx context.Context, messageID int64, viewContent string) ([]model.ContentBlock, error) {
	if blocks, err := parseMessageBlocks(viewContent); err == nil && len(blocks) > 0 {
		return blocks, nil
	}
	if !store.ReadDBReady() {
		return nil, nil
	}
	// Filter streaming = 0 in SQL (matching backfillMissingSummaries) so a
	// half-persisted placeholder row can never be read as the final answer.
	var content string
	if err := store.ReadDB().QueryRowContext(
		ctx,
		"SELECT content FROM chat_history WHERE id = ? AND streaming = 0",
		messageID,
	).Scan(&content); err != nil {
		return nil, err
	}
	return parseMessageBlocks(content)
}

// parseMessageBlocks unmarshals message content into its ContentBlock array.
func parseMessageBlocks(content string) ([]model.ContentBlock, error) {
	var parsed struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return nil, err
	}
	return parsed.Blocks, nil
}

// triggerChatRecommendation generates a next-step recommendation (推荐回复) after
// an assistant reply completes, using the shared ai_summary LLM config. Emits a
// chat_recommendation WS event when a recommendation is produced.
//
// ctx comes from the caller: triggerChatSummarization hands over a context
// derived with context.WithoutCancel, so the session's cancel() does not abort
// this goroutine's LLM call (which legitimately outlives the reply stream).
// The call is bounded by the 60s timeout established inside this function; a
// recover() wraps the body so a panic here can never crash the process — it
// runs detached from the main session goroutine.
func triggerChatRecommendation(ctx context.Context, sessionID, projectPath string, messageID int64, blocks []model.ContentBlock) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("chat recommendation goroutine panicked",
				slog.String("session_id", sessionID),
				slog.Any("panic", r),
				slog.String("stack", string(debug.Stack())))
		}
	}()
	if ctx.Err() != nil {
		return
	}
	if !model.ConfigInstance.Chat.RecommendEnabled {
		return
	}
	if !model.ConfigInstance.AISummary.SummaryConfigured() {
		return
	}
	conclusion := AssistantConclusion(sessionID, blocks)
	if strings.TrimSpace(conclusion) == "" {
		return
	}

	summarizer := summarize.NewAISummarizer(model.ConfigInstance.AISummary)
	if summarizer == nil {
		return
	}

	// Gather the most recent conversation turns (user messages in full,
	// assistant messages as their conclusion) so the recommendation can account
	// for the user's recent intent.
	conversation := recentConversation(ctx, sessionID, model.ConfigInstance.Chat.RecommendContextMessages)
	commands := quickCommandList(projectPath)
	projContext := projectContext(projectPath)

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	recommendation, err := summarize.RecommendNextStep(ctx, summarizer, conversation, commands, projContext, conclusion, "zh")
	if err != nil {
		slog.Debug("chat recommendation failed", slog.String("session_id", sessionID), slog.String("err", err.Error()))
		return
	}
	recommendation = strings.TrimSpace(recommendation)
	if recommendation == "" {
		return
	}

	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEvent(ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		ID:    ws.GenerateEventID(),
		Event: "chat_recommendation",
		Data: ws.ChatRecommendationData{
			SessionID:      sessionID,
			ProjectPath:    projectPath,
			MessageID:      messageID,
			Recommendation: recommendation,
		},
	})
	slog.Info("chat recommendation emitted", slog.String("session_id", sessionID))

	// Persist so the recommendation is available even if the client was offline
	// when the session completed (e.g. APP not open at the time).
	SaveChatRecommendation(sessionID, projectPath, messageID, recommendation)
}

// SaveChatRecommendation persists a conversation recommendation so it can be
// fetched later (e.g. when a client that was offline opens the session).
func SaveChatRecommendation(sessionID, projectPath string, messageID int64, recommendation string) {
	// project_id is an INTEGER column: binding the path here would store the raw
	// string (SQLite's INTEGER affinity does not convert non-numeric text), so the
	// row would be unattributable to any project.
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		slog.Debug("failed to resolve project for chat recommendation", slog.String("session_id", sessionID), slog.String("err", idErr.Error()))
		return
	}
	_, err := store.WriteExec(
		"INSERT INTO chat_recommendations (session_id, project_id, message_id, recommendation) VALUES (?, ?, ?, ?)",
		sessionID, projectID, messageID, recommendation,
	)
	if err != nil {
		slog.Debug("failed to persist chat recommendation", slog.String("session_id", sessionID), slog.String("err", err.Error()))
	}
}

// LatestChatRecommendation returns the most recent recommendation for a session
// that was generated for the given assistant message. If no recommendation
// belongs to that exact message (e.g. it was generated for an earlier reply, or
// has not been produced yet), it returns "" so the client never surfaces a
// stale recommendation from a previous reply. Returns empty string if none.
func LatestChatRecommendation(ctx context.Context, sessionID string, messageID int64) string {
	var rec string
	err := store.ReadDB().QueryRowContext(
		ctx,
		"SELECT recommendation FROM chat_recommendations WHERE session_id = ? AND message_id = ? ORDER BY id DESC LIMIT 1",
		sessionID, messageID,
	).Scan(&rec)
	if err != nil {
		return ""
	}
	return rec
}

// recentConversation returns the text of the most recent n messages in a
// session. User messages are included in full; assistant messages are reduced
// to their conclusion (text after the last tool_use). Limited to n messages
// (0 or negative = no context).
func recentConversation(ctx context.Context, sessionID string, n int) []string {
	if n <= 0 {
		return nil
	}
	messages, err := GetMessagesBySessionID(sessionID)
	if err != nil {
		slog.Debug("chat recommendation: failed to load messages for context", slog.String("session_id", sessionID), slog.String("err", err.Error()))
		return nil
	}
	var texts []string
	for i := len(messages) - 1; i >= 0 && len(texts) < n; i-- {
		var text string
		switch messages[i].Role {
		case "user":
			text = ExtractPlainText(messages[i].Content)
		case "assistant":
			// GetMessagesBySessionID strips the blocks of any assistant message
			// that already has a reading summary (summarizeContentForView yields
			// an empty {"blocks":[]}). Re-read the raw content so the conclusion
			// the recommendation LLM sees is the real answer, not nothing.
			blocks, _ := rawAssistantBlocks(ctx, messages[i].ID, messages[i].Content)
			text = assistantConclusionFromBlocks(sessionID, blocks)
			// Legacy assistant content that is not blocks JSON (bare content
			// array, ACP notification wrapper, plain text) parses to zero blocks;
			// fall back to plain-text extraction so such messages still contribute
			// context instead of being silently skipped.
			if text == "" {
				text = ExtractPlainText(messages[i].Content)
			}
		default:
			continue
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		texts = append([]string{text}, texts...) // keep chronological order
	}
	return texts
}

// assistantConclusionFromBlocks extracts the conclusion text from an already
// parsed ContentBlock array: the last answer (text after the last tool_use),
// plus any AskUserQuestion cards so the recommendation prompt can reference
// the options. Group-chat protocol tags are stripped only for group sessions
// (see AssistantConclusion). Returns an empty string when there are no blocks.
func assistantConclusionFromBlocks(sessionID string, blocks []model.ContentBlock) string {
	if len(blocks) == 0 {
		return ""
	}
	conclusion := AssistantConclusion(sessionID, blocks)
	if q := askQuestionText(blocks); q != "" {
		conclusion += q
	}
	return conclusion
}

// askQuestionText renders any AskUserQuestion cards in the assistant blocks as
// plain text, reusing extractSummaryCards to parse them. Covers both the
// <clawbench-ask-question> tag form (cards.AskQuestions) and the converted AskUserQuestion
// tool_use form (cards.Tools[].Input["questions"]). Only AskUserQuestion ever
// lands in cards.Tools (see isSummaryCardTool), so the input key check below is
// what guards against non-question tools.
func askQuestionText(blocks []model.ContentBlock) string {
	cards := extractSummaryCards(blocks)
	var qs []model.AskQuestionCard
	qs = append(qs, cards.AskQuestions...)
	for _, tool := range cards.Tools {
		// Normalize first: a tool input may use a malformed shape (flat
		// question+options, an items wrapper, choices instead of options) that
		// the strict JSON decode below would reject, silently dropping the
		// questions from the recommendation prompt.
		for _, item := range askquestion.NormalizeInput(tool.Input) {
			card := model.AskQuestionCard{
				Header:      item.Header,
				MultiSelect: item.MultiSelect,
				Question:    item.Question,
			}
			for _, opt := range item.Options {
				card.Options = append(card.Options, model.AskQuestionOption{
					Label:       opt.Label,
					Description: opt.Description,
				})
			}
			qs = append(qs, card)
		}
	}
	if len(qs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n[AI asks the user to choose]\n")
	for _, q := range qs {
		if q.Question != "" {
			b.WriteString("Question: " + q.Question + "\n")
		}
		for _, o := range q.Options {
			if o.Label == "" {
				continue
			}
			if o.Description != "" {
				b.WriteString("- " + o.Label + " (" + o.Description + ")\n")
			} else {
				b.WriteString("- " + o.Label + "\n")
			}
		}
	}
	return b.String()
}

// quickCommandList returns the quick-send command bodies available for a
// project, so the recommendation can suggest the actual command to run.
func quickCommandList(projectPath string) []string {
	items, err := GetChatQuickSend(projectPath)
	if err != nil {
		slog.Debug("chat recommendation: failed to load quick commands", slog.String("project", projectPath), slog.String("err", err.Error()))
		return nil
	}
	return quickCommandDetails(items)
}

// quickCommandDetails extracts just the command body from each item, omitting
// the label, so the recommendation recommends the command itself rather than
// its title.
func quickCommandDetails(items []ChatQuickSendItem) []string {
	commands := make([]string, 0, len(items))
	for _, it := range items {
		if cmd := strings.TrimSpace(it.Command); cmd != "" {
			commands = append(commands, cmd)
		}
	}
	return commands
}

// projectContextFiles are the project context files loaded (in order) as
// stable recommendation context. Their content rarely changes, so it forms a
// good prompt-cacheable prefix.
var projectContextFiles = []string{"AGENTS.md", "CLAUDE.md", "CODEBUDDY.md", "GEMINI.md", "README.md"}

// projectContextMaxBytes caps how much of the chosen file is injected, so a very
// large AGENTS.md (or README.md) cannot bloat the cheap recommendation call.
const projectContextMaxBytes = 4096

// projectContext loads the project context files (AGENTS.md, CLAUDE.md,
// CODEBUDDY.md, GEMINI.md, README.md) as a bounded, deterministic string for the
// recommendation's stable context. Only the FIRST non-empty file in the chain is
// used — files are never stacked. Missing, unreadable, or empty files are
// skipped. The byte prefix stays stable across turns, which is what lets prompt
// caching hit.
func projectContext(projectPath string) []string {
	if projectPath == "" {
		return nil
	}
	for _, name := range projectContextFiles {
		if text := readContextFile(projectPath, name); text != "" {
			return []string{"--- " + name + " ---\n" + text}
		}
	}
	return nil
}

// readContextFile reads a single project file, capped at projectContextMaxBytes,
// returning "" if the file is missing, unreadable, or empty/whitespace-only.
func readContextFile(projectPath, name string) string {
	data, err := os.ReadFile(filepath.Join(projectPath, name))
	if err != nil {
		return ""
	}
	text := string(data)
	if len(text) > projectContextMaxBytes {
		text = text[:projectContextMaxBytes]
	}
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// RespondPermission delivers a user's approval/rejection response to a pending
// ACP permission request. Extracted from the HTTP handler so it can be called
// from both the WS handler and the HTTP endpoint.
func RespondPermission(sessionID, toolCallID, optionID string, cancelled bool) error {
	// Resolve ClawBench session ID → ACP session ID via agent ID
	agentID := GetSessionAgentID(sessionID)
	if agentID == "" {
		return fmt.Errorf("session not found: %s", sessionID)
	}

	// The frontend sends the permissionBlockID (prefixed with "perm_") as
	// toolCallId. Strip the prefix to recover the original ACP tool call ID
	// used in PermissionKey.
	toolCallID = stripPermissionBlockPrefix(toolCallID)

	mgr := ai.GetACPConnManager()

	// Group fallback: in a group the frontend only knows the GROUP session id
	// (that is the timeline it is subscribed to and the id it echoes back), but
	// every member runs on its own ACP connection keyed by the MEMBER ROW id.
	// The group row itself never runs a turn, so there is no connection under
	// the group id — probe the members for the one holding this tool call.
	// Without this, a group approval finds nothing, returns not-found (HTTP
	// 404), and the member's turn stays blocked on its pending permission until
	// the stall watchdog or a user cancel.
	if GetSessionType(sessionID) == groupSessionType {
		if respondGroupPermission(mgr, sessionID, toolCallID, optionID, cancelled) {
			slog.Info("permission respond: user responded to group member permission request",
				"group_id", sessionID, "tool_call_id", toolCallID,
				"option_id", optionID, "cancelled", cancelled)
			return nil
		}
		slog.Warn("permission respond: no pending permission found",
			"session_id", sessionID, "tool_call_id", toolCallID)
		return fmt.Errorf("no pending permission found for session %s, tool %s", sessionID, toolCallID)
	}

	// Single-agent path: the session's own connection owns the request.
	conn := mgr.GetConn(sessionID)
	if conn == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	client := conn.GetClient()
	if client == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}

	// We need the ACP session ID to construct the permission key.
	acpSessionID := conn.AcpSID()
	if acpSessionID == "" {
		return fmt.Errorf("ACP session not found: %s", sessionID)
	}

	key := ai.PermissionKey(acpSessionID, toolCallID)

	ok := client.RespondPermission(key, optionID, cancelled)
	if !ok {
		slog.Warn(
			"permission respond: no pending permission found",
			"session_id", sessionID,
			"tool_call_id", toolCallID,
		)
		return fmt.Errorf("no pending permission found for session %s, tool %s", sessionID, toolCallID)
	}

	slog.Info(
		"permission respond: user responded to permission request",
		"session_id", sessionID,
		"tool_call_id", toolCallID,
		"option_id", optionID,
		"cancelled", cancelled,
	)

	return nil
}

// RespondElicitation delivers the user's answer to a pending ACP form
// elicitation (the blocking `elicitation/create` request an agent such as
// OpenCode uses for its question tool — see ai.ClawBenchACPClient.
// UnstableCreateElicitation). The elicitation id is generated by the ACP layer
// and is unique per request, so it alone identifies the pending call; the
// session id only decides which connection to look at.
func RespondElicitation(sessionID, elicitationID string, content map[string]any) error {
	if elicitationID == "" {
		return fmt.Errorf("elicitation id is empty")
	}
	mgr := ai.GetACPConnManager()

	// Group fallback, same reasoning as RespondPermission: the frontend only
	// knows the GROUP session id, but the member row owns the connection.
	if GetSessionType(sessionID) == groupSessionType {
		if respondGroupElicitation(mgr, sessionID, elicitationID, content) {
			return nil
		}
		return fmt.Errorf("no pending elicitation found for group %s", sessionID)
	}

	conn := mgr.GetConn(sessionID)
	if conn == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	client := conn.GetClient()
	if client == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	if !client.RespondElicitation(elicitationID, content) {
		return fmt.Errorf("no pending elicitation: %s", elicitationID)
	}
	slog.Info("elicitation respond: user answered",
		"session_id", sessionID, "elicitation_id", elicitationID, "fields", len(content))
	return nil
}

// respondGroupElicitation finds the member connection holding the pending
// elicitation. The id is unique, so at most one member matches.
func respondGroupElicitation(mgr *ai.ACPConnManager, groupID, elicitationID string, content map[string]any) bool {
	members, err := ListGroupMembers(groupID)
	if err != nil {
		return false
	}
	for _, m := range members {
		conn := mgr.GetConn(m.ID)
		if conn == nil {
			continue
		}
		client := conn.GetClient()
		if client == nil {
			continue
		}
		if !client.HasPendingElicitation(elicitationID) {
			continue
		}
		if client.RespondElicitation(elicitationID, content) {
			return true
		}
	}
	return false
}

// stripPermissionBlockPrefix removes the "perm_" prefix the ACP layer adds to
// the PermissionApproval card's block id, recovering the ACP tool call id used
// as part of PermissionKey.
func stripPermissionBlockPrefix(toolCallID string) string {
	const prefix = "perm_"
	if strings.HasPrefix(toolCallID, prefix) {
		return toolCallID[len(prefix):]
	}
	return toolCallID
}

// respondGroupPermission locates the member whose connection holds the pending
// request and answers it. The tool call id is unique per turn, so at most one
// member matches; every other member's connection is left untouched.
func respondGroupPermission(mgr *ai.ACPConnManager, groupID, toolCallID, optionID string, cancelled bool) bool {
	members, err := ListGroupMembers(groupID)
	if err != nil {
		return false
	}
	for _, m := range members {
		conn := mgr.GetConn(m.ID)
		if conn == nil {
			continue
		}
		client := conn.GetClient()
		if client == nil {
			continue
		}
		acpSessionID := conn.AcpSID()
		if acpSessionID == "" {
			continue
		}
		key := ai.PermissionKey(acpSessionID, toolCallID)
		// Only answer the connection that actually owns this tool call.
		if !client.HasPendingPermission(key) {
			continue
		}
		if client.RespondPermission(key, optionID, cancelled) {
			return true
		}
	}
	return false
}
