package handler

import (
	"testing"

	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ACP LoadSession replays write chat_history directly instead of going through
// service.AddChatMessage, so they must fill preview themselves. Without this
// guard a resumed conversation silently falls back to parsing every assistant
// body on each index read — the exact cost the preview column exists to avoid.
func TestPersistReplayMessages_WritesAssistantPreview(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Replay", "claude", "", "default", "chat")
	require.NoError(t, err)

	messages := []replayMessage{
		{role: "user", content: `{"blocks":[{"type":"text","text":"你好"}]}`},
		{role: "assistant", content: `{"blocks":[{"type":"text","text":"回放出来的结论"}]}`},
	}
	inserted := persistReplayMessages(sessionID, env.ProjectDir, "claude", messages)
	require.Equal(t, 2, inserted)

	var preview string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT preview FROM chat_history WHERE session_id = ? AND role = 'assistant'",
		sessionID,
	).Scan(&preview))
	assert.Equal(t, "回放出来的结论", preview)
}
