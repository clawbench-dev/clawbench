package service

import (
	"clawbench/internal/ai"
	"clawbench/internal/store"
)

// group_member_request.go fixes the resume signals for a group member's turn.
//
// A member session row carries NO chat_history rows (all group messages live on
// the group timeline), so every chat_history-derived signal BuildChatRequest
// computes is wrong for a member:
//   - SessionHasAssistant  -> false => Resume=false
//   - GetChatMessageCount  -> 0     => HasConversationHistory=false
//
// The member's real memory signal is its own external_session_id (written by
// captureExternalSessionID on the member row, connection semantics).
//
// CRITICAL: req.SessionID is the ACP connection-pool key. For ACP it MUST stay
// the member row id — overwriting it with the ACP session id would create a
// second, wrong pool entry, lose auto-approve, and break resume. Only CLI
// backends need SessionID switched to the external id (that value is what gets
// passed to --resume).
func applyMemberResumeOverrides(req *ai.ChatRequest, externalSessionID string, isACP bool) {
	hasMemory := externalSessionID != ""
	req.Resume = hasMemory
	req.HasConversationHistory = hasMemory
	if hasMemory {
		// >0 signals "has history" to the periodic system-prompt re-injection.
		req.AssistantMessageCount = 1
	}
	if !isACP && hasMemory {
		req.SessionID = externalSessionID
	}
	// ACP: leave req.SessionID as the member row id (pool key).
	//
	// The resume flags above decide whether the system prompt is re-sent, so the
	// user-identity injection has to be re-evaluated after them: BuildChatRequest
	// decided while Resume was still false and left the identity in the system
	// prompt, which a resumed member turn never re-sends.
	EnsureUserIdentityInPrompt(req)
}

// ApplyNodeResumeOverrides fixes the resume flags for a workflow node turn.
//
// A node session's memory signal is its own external_session_id (connection
// semantics), the same shape as a group member row. One node EXECUTION is one
// session and it does now keep its own chat_history, but "resume this backend
// session" is still decided by the external id: the 2nd turn of the same
// execution (answering a question, resuming after a restart) must resume the
// CLI/ACP session the first turn opened, or the model loses the question it
// just asked. This is the exported entry point the workflow runner uses after
// BuildChatRequest.
func ApplyNodeResumeOverrides(req *ai.ChatRequest, sessionID, agentID string) {
	applyMemberResumeOverrides(req, store.GetExternalSessionID(sessionID), resolveIsACP(agentID))
}
