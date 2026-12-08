package codebuddy

import (
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends/codebuddy/meta"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

// A chunk whose requestId the CURRENT turn already used is this turn's own
// output, even when the id also appeared in the previous turn. CodeBuddy reuses
// ids (the agent-initiated drain turn does it by design), and classifying such a
// chunk as "replay" silently removed a stretch of the reply — from the screen
// and from the database, since the accumulator reads the same filtered stream.
func TestIsReplayedTurnMeta_CurrentTurnIDIsNeverAReplay(t *testing.T) {
	conn := ai.NewACPConnForTest(&model.Agent{ID: "cb", Backend: "codebuddy"}, "sess-current-id")

	// Turn 1 used id "shared" and completed.
	conn.NoteTurnRequestIDForTest("shared")
	conn.SetLastCompletedRequestIDsForTest([]string{"shared"})
	conn.ResetTurnRequestIDsForTest() // a new turn starts

	// Turn 2 uses the same id: the FIRST chunk looks like a replay (nothing in
	// this turn has used it yet) — that is the known defect this filter exists
	// for, so it is still dropped.
	assert.True(t, isReplayedTurnMeta(conn, map[string]any{meta.RequestID: "shared"}),
		"a reused id before this turn produced anything is still a replay")

	// Once this turn has produced output under that id, the id is its own.
	conn.NoteTurnRequestIDForTest("shared")
	assert.False(t, isReplayedTurnMeta(conn, map[string]any{meta.RequestID: "shared"}),
		"mid-turn output under an id this turn already used must NOT be dropped")
}

func TestIsReplayedTurnMeta_UnknownIDIsNotAReplay(t *testing.T) {
	conn := ai.NewACPConnForTest(&model.Agent{ID: "cb", Backend: "codebuddy"}, "sess-unknown-id")
	conn.SetLastCompletedRequestIDsForTest([]string{"old"})
	assert.False(t, isReplayedTurnMeta(conn, map[string]any{meta.RequestID: "brand-new"}))
	assert.False(t, isReplayedTurnMeta(conn, map[string]any{}), "no id → nothing to compare")
}
