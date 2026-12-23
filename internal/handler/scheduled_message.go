package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// ScheduledMessageHandler manages future-dated user messages ("send at 12:30").
//
//	POST   /api/ai/scheduled?session_id=xxx — schedule a message
//	GET    /api/ai/scheduled?session_id=xxx — list pending entries of a conversation
//	PATCH  /api/ai/scheduled?session_id=xxx&id=N — move an entry to a new time
//	DELETE /api/ai/scheduled?session_id=xxx&id=N — cancel an entry
//
// A scheduled message is NOT a queued message: the queue means "the session is
// busy, send as soon as it frees up". This endpoint only stores the waiting
// state; the delivery worker hands the message to the ordinary send path when
// its time comes (see service.StartScheduledMessageWorker).
func ScheduledMessageHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		handleScheduledCreate(w, r)
	case http.MethodGet:
		handleScheduledList(w, r)
	case http.MethodPatch:
		handleScheduledUpdate(w, r)
	case http.MethodDelete:
		handleScheduledCancel(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func handleScheduledCreate(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}
	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}

	// A workflow run session is driven by its run: a timed message delivered
	// hours later would hit the run row, which has no agent of its own. Refused
	// (the UI hides the schedule button on run sessions too).
	if rejectWorkflowRunSession(w, r, sessionID, "WorkflowRunNotAllowed") {
		return
	}

	var req struct {
		Message   string            `json:"message"`
		FilePaths []string          `json:"filePaths"`
		Files     []model.FileEntry `json:"files"`
		SendAt    string            `json:"sendAt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	sendAt, ok := parseScheduledSendAt(w, r, req.SendAt)
	if !ok {
		return
	}
	// Same file validation as the queue/chat endpoints: reject traversal and
	// resolve to absolute paths, so the stored entry can be delivered verbatim
	// hours later.
	validatedFiles, ok := validateQueueFiles(w, r, projectPath, req.FilePaths, req.Files)
	if !ok {
		return
	}

	info := service.GetSessionFullInfo(sessionID)
	if info == nil {
		writeLocalizedError(w, r, model.NotFound(nil, "SessionNotFound"))
		return
	}

	id, err := service.AddScheduledMessage(projectPath, info.Backend, sessionID, req.Message, validatedFiles, sendAt)
	if err != nil {
		writeScheduledError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func handleScheduledList(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return
	}
	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return
	}
	items, err := service.ListScheduledMessages(sessionID)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{jsonItems: items})
}

func handleScheduledUpdate(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	sessionID, id, ok := requireScheduledTarget(w, r, projectPath)
	if !ok {
		return
	}
	// Every field is optional: the editor saves text/attachments, the
	// "change time" control saves sendAt, and neither should have to resend the
	// other (re-validating untouched attachments can fail on a file deleted
	// from disk in the meantime).
	var req struct {
		SendAt    string            `json:"sendAt"`
		Message   *string           `json:"message"`
		FilePaths []string          `json:"filePaths"`
		Files     []model.FileEntry `json:"files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	update := service.ScheduledUpdate{Content: req.Message}
	if req.Message != nil {
		validatedFiles, filesOK := validateQueueFiles(w, r, projectPath, req.FilePaths, req.Files)
		if !filesOK {
			return
		}
		update.Files = validatedFiles
		update.FilesSet = true
	}
	if req.SendAt != "" {
		sendAt, sendOK := parseScheduledSendAt(w, r, req.SendAt)
		if !sendOK {
			return
		}
		update.SendAt = &sendAt
	}
	if update.Content == nil && update.SendAt == nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	found, err := service.UpdateScheduledMessage(sessionID, id, update)
	if err != nil {
		writeScheduledError(w, r, err)
		return
	}
	if !found {
		writeLocalizedErrorf(w, r, http.StatusConflict, "ScheduledNotFound")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func handleScheduledCancel(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	sessionID, id, ok := requireScheduledTarget(w, r, projectPath)
	if !ok {
		return
	}
	found, err := service.CancelScheduledMessage(sessionID, id)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if !found {
		// Already delivered, already cancelled, or never existed. A decline, not
		// an error: the user's intent (it must not be sent) is satisfied either
		// way, and the client refreshes its list to show the real state.
		//
		// The one case worth naming separately is a delivery in flight: the
		// worker claimed the row milliseconds ago, so "已发出或已取消" would be a
		// guess. The row is still cancellable in neither case, but the message
		// tells the user what actually happened.
		if status, ok := service.GetScheduledMessageStatus(sessionID, id); ok && status == service.ScheduledStatusSending {
			writeLocalizedErrorf(w, r, http.StatusConflict, "ScheduledSending")
			return
		}
		writeLocalizedErrorf(w, r, http.StatusConflict, "ScheduledNotFound")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// requireScheduledTarget reads and validates the (session_id, id) pair shared by
// PATCH and DELETE, writing the response itself on failure.
func requireScheduledTarget(w http.ResponseWriter, r *http.Request, projectPath string) (string, int64, bool) {
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "SessionIdRequired")
		return "", 0, false
	}
	if !requireSessionOwnership(w, r, sessionID, projectPath) {
		return "", 0, false
	}
	rawID := r.URL.Query().Get("id")
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return "", 0, false
	}
	return sessionID, id, true
}

// parseScheduledSendAt decodes the RFC3339 time the client picked.
func parseScheduledSendAt(w http.ResponseWriter, r *http.Request, raw string) (time.Time, bool) {
	if raw == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ScheduledSendAtRequired")
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return time.Time{}, false
	}
	return t, true
}

// writeScheduledError maps the service-level sentinel errors to HTTP statuses.
func writeScheduledError(w http.ResponseWriter, r *http.Request, err error) {
	switch service.ScheduledMessageErrorCode(err) {
	case "ScheduledEmpty":
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MessageOrFilesRequired")
	case "ScheduledSendAtInPast":
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ScheduledSendAtInPast")
	case "ScheduledSendAtTooFar":
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ScheduledSendAtTooFar")
	case "ScheduledSessionUnavailable":
		writeLocalizedError(w, r, model.NotFound(nil, "SessionNotFound"))
	case "ScheduledNotFound":
		writeLocalizedErrorf(w, r, http.StatusConflict, "ScheduledNotFound")
	default:
		slog.Error("scheduled: request failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	}
}
