package codebuddy

import (
	"clawbench/internal/ai"
	"clawbench/internal/ai/backends/codebuddy/meta"
)

// isReplayedTurnMeta reports whether a notification's _meta belongs to the
// previous, already-completed turn rather than the current one.
//
// CodeBuddy re-emits the tail of the previous turn when an ACP session is
// reused across prompts: both agent_message_chunk (stale text) and
// usage_update (stale trace identity) have been observed carrying the previous
// turn's requestId. Anything derived from that _meta would otherwise be
// attributed to the current turn.
//
// The comparison is against the SET of requestIds the previous turn was seen to
// use, not against one scalar. A CodeBuddy turn is not guaranteed a single
// requestId — every model generation / message group inside the turn gets its
// own — and the replay carries the turn's LAST id while the accumulator keeps
// the FIRST (first-wins merge). Comparing against a single value therefore
// missed the replay entirely and let the stale text through; production
// incident fffc1395 showed the new reply prefixed by the previous message's
// full conclusion.
//
// Registered as ai.ACPBehavior.IsReplayedTurnMeta. It lives here rather than in
// internal/ai because "which backends can be compared across turns" is this
// backend's own fact: other backends' requestIds are not comparable, and their
// genuine chunks could share an id with the baseline.
func isReplayedTurnMeta(conn *ai.ACPConn, payload map[string]any) bool {
	if conn == nil || len(payload) == 0 {
		return false
	}
	rid := meta.RequestIDOf(payload)
	if rid == "" {
		return false
	}
	// Already used by the turn that is running: this is its own output, not a
	// replay of the previous one. Without this, a chunk carrying a reused id
	// mid-reply was dropped as "stale" — the reply lost that stretch both on
	// screen and in the DB (the accumulator reads the same filtered stream).
	if ai.ACPConnIsCurrentTurnRequestID(conn, rid) {
		return false
	}
	return ai.ACPConnIsCompletedTurnRequestID(conn, rid)
}
