package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A backend-native fork resumes the agent's own session, so BuildChatRequest
// must still carry the rendered history as a FALLBACK — and mark it so the ACP
// layer only injects it when the resume failed and a fresh session was started.
func TestBuildChatRequest_BackendForkCarriesFallback(t *testing.T) {
	db := setupTestDBForSessionCommand(t)
	defer func() { _ = db.Close() }()

	_, err := db.Exec(`INSERT INTO chat_sessions
		(id, project_id, backend, title, agent_id, agent_source, model, session_type, external_session_id, context_state)
		VALUES ('bf-s1', 1, 'claude', 't', 'a', 'default', '', 'chat', 'acp-fork', '{"fork_backend":true}')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO chat_history
		(project_id, role, content, preview, session_id, backend, agent_id, streaming)
		VALUES (1, 'user', 'hello', '', 'bf-s1', 'claude', '', 0)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO chat_history
		(project_id, role, content, preview, session_id, backend, agent_id, streaming)
		VALUES (1, 'assistant', 'hi', '', 'bf-s1', 'claude', '', 0)`)
	require.NoError(t, err)

	req := BuildChatRequest("next", "bf-s1", "/proj", "claude", "a", "", "", "", "/proj", false)
	assert.True(t, req.Resume, "the agent-side fork is resumed, not replayed")
	assert.NotEmpty(t, req.ForkContext, "the first turn must carry the fallback history")
	assert.True(t, req.ForkContextOnFreshSession,
		"the text is a fallback: it must not be injected when the resume succeeds")

	ClearBackendForkPending("bf-s1")
	req = BuildChatRequest("next", "bf-s1", "/proj", "claude", "a", "", "", "", "/proj", false)
	assert.Empty(t, req.ForkContext, "the fallback is consumed after the first clean turn")
	assert.False(t, req.ForkContextOnFreshSession)
}
