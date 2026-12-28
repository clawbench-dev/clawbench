package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

// ServeSessionRewind handles POST /api/ai/session/rewind — the "回溯/Rewind"
// action that truncates a session's history IN PLACE at an earlier assistant
// message and resets the AI-side session so the conversation restarts there.
//
// Semantics:
//   - The anchor message (beforeMessageId) and everything before it are kept;
//     all messages after it are deleted from chat_history (and child tables).
//   - external_session_id is cleared and the live ACP connection closed, so the
//     next user send creates a brand-new ACP session whose first prompt gets the
//     retained history injected as fork-context (the existing fork flow — see
//     buildChatRequest's `resume && resolvedExtID == ""` branch).
//   - The plain text of the first removed user message is still reported as
//     restoredText (the field stays in the contract), but the frontend no longer
//     pre-fills the input box with it. Nothing is auto-sent.
//
// errNothingToRewind is returned by validateRewindRequest after it has already
// written a "NothingToRewind" 400 response; it exists only to stop the caller
// from proceeding with the rewind.
var errNothingToRewind = errors.New("nothing to rewind")

// validateRewindRequest checks the rewind anchor BEFORE any in-flight turn is
// cancelled: an invalid request (stale UI, double-click race, client bug) must
// fail fast with a 400 and must NOT first cancel the user's running AI stream.
// It also rejects no-op rewinds (nothing after the anchor).
func validateRewindRequest(w http.ResponseWriter, r *http.Request, sessionID string, beforeMessageID int64) error {
	// Validate the rewind anchor BEFORE cancelling any in-flight turn: an invalid
	// request (stale UI, double-click race, client bug) must fail fast with a 400
	// and must NOT first cancel the user's running AI stream.
	if err := service.ValidateRewindAnchor(sessionID, beforeMessageID); err != nil {
		slog.Info("session rewind: invalid anchor", "session_id", sessionID, "anchor_message", beforeMessageID, "error", err)
		switch {
		case errors.Is(err, service.ErrGroupNotRewindable):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "GroupNotRewindable")
		case errors.Is(err, service.ErrWorkflowRunNotRewindable):
			writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowRunNotAllowed")
		case errors.Is(err, service.ErrRewindAnchorNotFound),
			errors.Is(err, service.ErrRewindAnchorNotAssistant),
			errors.Is(err, service.ErrRewindAnchorStreaming):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRewindPoint")
		default:
			model.WriteError(w, model.Internal(err))
		}
		return err
	}

	// Nothing follows the anchor — a no-op rewind. Return before cancelling any
	// running turn or touching the AI-side mapping: a last-message rewind must
	// be a pure 400 with no side effects.
	trailing, err := service.CountMessagesAfterAnchor(sessionID, beforeMessageID)
	if err != nil {
		model.WriteError(w, model.Internal(err))
		return err
	}
	if trailing == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NothingToRewind")
		return errNothingToRewind
	}
	return nil
}

//nolint:gocyclo // 顺序校验 + 执行回退，拆分反而难读
func ServeSessionRewind(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	var req struct {
		SessionID       string `json:"sessionId"`
		BeforeMessageID int64  `json:"beforeMessageId"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.SessionID == "" || req.BeforeMessageID <= 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRewindPoint")
		return
	}

	// Verify the session belongs to the requesting project
	if sessionProject := service.GetSessionProjectPath(req.SessionID); sessionProject != projectPath {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	if err := validateRewindRequest(w, r, req.SessionID, req.BeforeMessageID); err != nil {
		return
	}

	// Cancel an in-flight turn before truncating. The executor's post-cancel
	// persistence writes are all serialized under the global writeMu and target
	// the streaming row by id — once truncation deletes that row they become
	// no-ops (FinalizeStreamingMessage affects 0 rows, tool/metadata writes hit a
	// deleted message_id). Proceeding immediately mirrors Archive/Destroy/Reset.
	if service.IsSessionRunning(req.SessionID) {
		slog.Info("session rewind: cancelling running session", "session_id", req.SessionID)
		service.CancelSession(req.SessionID)
		// Wait for the executor goroutine to fully finish its Finalize before
		// truncating. CancelSession is asynchronous — the goroutine still drains
		// and finalizes after cancel(). Truncating in that window could let a
		// late FinalizeStreamingMessage / UpdateStreamingMessage (which target
		// the streaming row by id) land on the preserved anchor row. Bounded
		// wait; a timeout only logs and proceeds (the remaining race is the same
		// as Archive/Destroy).
		service.WaitSessionStreamDrained(req.SessionID, 2*time.Second)
	}

	res, err := service.TruncateSessionAfterMessage(req.SessionID, req.BeforeMessageID)
	if err != nil {
		slog.Error("handler: failed to rewind session", "session_id", req.SessionID, "error", err)
		switch {
		case errors.Is(err, service.ErrGroupNotRewindable):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "GroupNotRewindable")
		case errors.Is(err, service.ErrWorkflowRunNotRewindable):
			writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowRunNotAllowed")
		case errors.Is(err, service.ErrRewindAnchorNotFound),
			errors.Is(err, service.ErrRewindAnchorNotAssistant),
			errors.Is(err, service.ErrRewindAnchorStreaming):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRewindPoint")
		default:
			model.WriteError(w, model.Internal(err))
		}
		return
	}
	if res.DeletedCount == 0 && res.QueuedCount == 0 {
		// Nothing followed the anchor — a no-op rewind must not touch the AI-side
		// session mapping (clearing it would force a fresh session + full history
		// re-injection on the next message even though nothing was removed).
		//
		// QueuedCount is part of the guard because a queued message has no
		// chat_history row: a session whose only trailing work is queued is a
		// REAL rewind (the service already discarded it), and reporting
		// NothingToRewind there would tell the user nothing happened while their
		// message had just been deleted.
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NothingToRewind")
		return
	}

	// Clear the AI-side session mapping so the next prompt starts a fresh session
	// with the truncated history injected as context. Without this, the pool's
	// in-memory acpSID (or the DB external_session_id) would ResumeSession the old
	// agent transcript, whose context is longer than the truncated DB history.
	service.ClearExternalSessionID(req.SessionID)

	// Remove the connection from the pool SYNCHRONOUSLY so a re-send right after
	// this response (user edits the prefilled question and hits send) can never
	// reuse the stale conn — whose in-memory acpSID still points at the old,
	// longer transcript that ResumeSession would otherwise re-attach to. The
	// blocking close() (cmd.Wait) runs in a goroutine.
	if conn := ai.GetACPConnManager().RemoveConn(req.SessionID); conn != nil {
		go conn.Close()
	}

	// Broadcast a session_update so other open clients reload the truncated
	// history. WS-only: no push notification, no pending event.
	service.EmitSessionEventWSOnly(req.SessionID, "rewound", true)
	// 回退会把对话里的内容（含 AI 落盘的文件引用、应用数据）一起退回去，
	// 左侧页签看到的还是回退前的样子，给它们一次"去重取"的机会。
	service.BroadcastDataChanged(projectPath, ws.DataScopeProject, "", req.SessionID)

	slog.Info("session rewound",
		slog.String("session", req.SessionID),
		slog.Int64("anchor_message", req.BeforeMessageID),
		slog.Int64("deleted_messages", res.DeletedCount))

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		strSessionID:   req.SessionID,
		"restoredText": res.RestoredText,
		"deletedCount": res.DeletedCount,
	})
}
