package handler

import (
	"fmt"
	"net/http"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// ServeConversationIndex returns lightweight rows for every finalized message in
// a session (user messages and assistant previews), ordered by id ASC. Used for
// the conversation index navigation feature.
func ServeConversationIndex(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	sessionID, ok := requireSessionID(w, r)
	if !ok {
		return
	}
	// Read-only endpoint: an ARCHIVED session must still resolve (the read-only
	// chat shell shows archived conversations without restoring them). A
	// soft-deleted row is still 404.
	if !requireSessionOwnershipAny(w, r, sessionID, projectPath) {
		return
	}
	messages, err := service.GetConversationIndex(sessionID)
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to load conversation index")))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": messages})
}

// ServeToolCallDetail handles GET /api/ai/chat/tool-call — returns the full
// input/output for a single tool call from the chat_tool_calls table.
// Parameters: tool_id (required), message_id (required), session_id (optional).
// When the tool_id+message_id lookup fails, falls back to tool_id+session_id
// lookup if session_id is provided. This handles ACP sessions that can create
// multiple assistant messages, where the tool call may be stored under a
// different message_id.
func ServeToolCallDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	toolID := r.URL.Query().Get("tool_id")
	messageIDStr := r.URL.Query().Get("message_id")
	sessionID := r.URL.Query().Get("session_id")
	if toolID == "" || messageIDStr == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ToolIdAndMessageIdRequired")
		return
	}
	var messageID int64
	if _, err := fmt.Sscanf(messageIDStr, "%d", &messageID); err != nil || messageID <= 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidMessageId")
		return
	}

	record, err := service.GetToolCall(toolID, messageID)
	if err != nil || record == nil {
		// Fallback: look up by tool_id + session_id when message_id lookup fails.
		// This handles task executions with resume splits where the tool call
		// is stored under a different assistant message than the last one.
		if sessionID != "" {
			record, err = service.GetToolCallBySession(toolID, sessionID)
		}
		if err != nil || record == nil {
			writeLocalizedError(w, r, model.NotFound(fmt.Errorf("tool call not found"), "ToolCallNotFound"))
			return
		}
	}

	// Read-only endpoint: an ARCHIVED session must still resolve (the read-only
	// chat shell shows archived conversations without restoring them). A
	// soft-deleted row is still 404.
	if !requireSessionOwnershipAny(w, r, record.SessionID, projectPath) {
		return
	}

	if info := service.GetSessionFullInfoAny(record.SessionID); info != nil {
		record.Input, record.Output = ai.PresentStoredToolCall(info.Backend, record.Name, record.Input, record.Output)
	}

	writeJSON(w, http.StatusOK, record)
}
