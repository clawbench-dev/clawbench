package service

import (
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Session metadata lookups, exposed to the handler layer.
//
// The queries live in internal/store (session_reads.go). Archguard rule 3 says
// the handler layer goes through service for persistence, so the handler calls
// these functions instead of importing store.
//
// They are real functions that delegate, not the `var X = store.X` aliases the
// service split left behind.

// SessionInfo is the metadata snapshot of one session.
type SessionInfo = store.SessionInfo

// GetSessionFullInfo fetches a session's metadata including project_path in a
// single query. Returns nil if the session is not found or archived.
func GetSessionFullInfo(sessionID string) *SessionInfo {
	return store.GetSessionFullInfo(sessionID)
}

// GetSessionFullInfoAny is GetSessionFullInfo WITHOUT the archived filter.
func GetSessionFullInfoAny(sessionID string) *SessionInfo {
	return store.GetSessionFullInfoAny(sessionID)
}

// GetSessionBackend returns the backend of a session, or "" if not found or
// archived.
func GetSessionBackend(sessionID string) string {
	return store.GetSessionBackend(sessionID)
}

// GetSessionProjectPath returns the project path of an active session, or "".
func GetSessionProjectPath(sessionID string) string {
	return store.GetSessionProjectPath(sessionID)
}

// GetSessionProjectPathIncludeArchived is GetSessionProjectPath without the
// archived filter.
func GetSessionProjectPathIncludeArchived(sessionID string) string {
	return store.GetSessionProjectPathIncludeArchived(sessionID)
}

// GetSessionProjectPathAny returns a session's project_path whether or not it
// is archived, plus whether the session exists at all.
func GetSessionProjectPathAny(sessionID string) (string, bool) {
	return store.GetSessionProjectPathAny(sessionID)
}

// GetSessionAgentID returns the agent_id of an active (non-archived) session.
func GetSessionAgentID(sessionID string) string {
	return store.GetSessionAgentID(sessionID)
}

// GetExternalSessionID returns the backend's own session id for a session.
func GetExternalSessionID(sessionID string) string {
	return store.GetExternalSessionID(sessionID)
}

// GetSessionTitle returns the title of an active session.
func GetSessionTitle(sessionID string) (string, error) {
	return store.GetSessionTitle(sessionID)
}

// GetSessionTitleRenamed reports whether the title was set manually.
func GetSessionTitleRenamed(sessionID string) (bool, error) {
	return store.GetSessionTitleRenamed(sessionID)
}

// GetSessionTitlesBatch fetches titles for multiple active sessions.
func GetSessionTitlesBatch(sessionIDs []string) (map[string]string, error) {
	return store.GetSessionTitlesBatch(sessionIDs)
}

// GetMessagesBySessionIDRaw returns a session's finalized messages, oldest
// first.
func GetMessagesBySessionIDRaw(sessionID string) ([]model.ChatMessage, error) {
	return store.GetMessagesBySessionIDRaw(sessionID)
}

// GetMessagesBySessionIDRawIncludingStreaming also includes the session's
// in-flight replies.
func GetMessagesBySessionIDRawIncludingStreaming(sessionID string) ([]model.ChatMessage, error) {
	return store.GetMessagesBySessionIDRawIncludingStreaming(sessionID)
}

// GetMessagesBySessionIDRawAfter returns a session's finalized messages newer
// than afterID.
func GetMessagesBySessionIDRawAfter(sessionID string, afterID int64) ([]model.ChatMessage, error) {
	return store.GetMessagesBySessionIDRawAfter(sessionID, afterID)
}
