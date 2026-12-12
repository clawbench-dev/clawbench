package ai_test

// Agent Team member cards must not become their own parent.
//
// This cannot live in an internal (`package ai`) test: the parent link for team
// members is resolved by CodeBuddy's frame-attribution hook, which only exists
// once the backend plugins are registered — and only the external test package
// can import them without closing the ai → backends → ai cycle (see
// backend_plugins_test.go). Without the plugins the hook is nil, the link is
// empty, and the assertion would pass against the buggy code too.

import (
	"context"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/ai/acptest"
	_ "clawbench/internal/ai/backends/all"
	"clawbench/internal/model"
)

// An Agent Team member's Agent card carries the member NAME, and the name →
// spawn-call join resolves that name to the card's OWN tool-call id. Stamping it
// made the card its own parent; the frontend renders a block under its parent
// and skips it in the flat loop, so the card — and every member block grouped
// beneath it — disappeared from the transcript. Measured on a real message
// (86043): both team members had parent_tool_call_id == their own id, and 637
// member blocks went with them.
func TestACPEvent_AgentTeamCardIsNotItsOwnParent(t *testing.T) {
	const cardID = "call_00_teamMemberCard"
	conn := ai.NewACPConnForTest(&model.Agent{ID: "a1", Backend: "codebuddy", Name: "team-lead"}, "cb-a1")
	// The join the spawn frame itself records — the reason the card resolves
	// its parent to its own id.
	conn.SetMemberToolCallID("backend", cardID)

	ch := make(chan ai.StreamEvent, 10)
	update := acp.SessionUpdate{
		ToolCall: &acp.SessionUpdateToolCall{
			ToolCallId:    acp.ToolCallId(cardID),
			SessionUpdate: "tool_call",
			Meta: acptest.Meta(map[string]any{
				"codebuddy.ai/memberName":   "backend",
				"codebuddy.ai/subagentType": "general-purpose",
				"codebuddy.ai/toolName":     "Agent",
			}),
		},
	}
	ai.MapACPSessionUpdateWithConnForTest(context.Background(), update, ch, conn, nil)

	var card *ai.StreamEvent
	for len(ch) > 0 {
		e := <-ch
		if e.Type == "tool_use" && e.Tool != nil && e.Tool.ID == cardID {
			card = &e
		}
	}
	require.NotNil(t, card, "the member's Agent card must still be emitted")
	assert.Empty(t, card.Tool.ParentToolCallID, "a card that resolves to itself must stay top-level")
	assert.Equal(t, "backend", card.MemberName, "the member attribution itself must be kept")
}
