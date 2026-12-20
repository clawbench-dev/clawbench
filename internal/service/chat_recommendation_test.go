package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- triggerChatRecommendation error paths ---

func TestTriggerChatRecommendation_RecommendError(t *testing.T) {
	// HelperModel server returns 500 → RecommendNextStep errors → no event.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecommendEnabled = true
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	blocks := []model.ContentBlock{{Type: "text", Text: "conclusion"}}
	triggerChatRecommendation(context.Background(), "sess-rec-err", "/test", 21, blocks)

	assert.Empty(t, sub.GetBufferedEvents(), "no event expected when recommendation call fails")
}

func TestTriggerChatRecommendation_CancelledContextShortCircuits(t *testing.T) {
	// When the session is cancelled/closed its ctx is cancelled before the
	// recommendation goroutine starts its (potentially 60s) LLM call. A cancelled
	// ctx must short-circuit before any network call / event emission.
	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecommendEnabled = true
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "https://example.com", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // session cancelled before the goroutine body runs

	blocks := []model.ContentBlock{{Type: "text", Text: "conclusion"}}
	triggerChatRecommendation(ctx, "sess-rec-cancelled", "/test", 21, blocks)

	assert.Empty(t, sub.GetBufferedEvents(), "no event expected when ctx is already cancelled")
}

func TestTriggerChatRecommendation_NilManager(t *testing.T) {
	// Recommendation succeeds but ws manager is nil → no broadcast, no panic.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Continue the work."}}]}`))
	}))
	defer srv.Close()

	_, teardown := setupTestDBForRecommend(t)
	defer teardown()
	ws.SetManagerForTest(nil)

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecommendEnabled = true
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	blocks := []model.ContentBlock{{Type: "text", Text: "conclusion"}}
	assert.NotPanics(t, func() {
		triggerChatRecommendation(context.Background(), "sess-rec-nilmgr", "/test", 22, blocks)
	})
}

// --- SaveChatRecommendation ---

// TestSaveChatRecommendation_StoresProjectID pins the column type: project_id is
// an INTEGER, and binding the project *path* to it stores the raw string, because
// SQLite's INTEGER affinity does not convert non-numeric text. The row then
// belongs to no project — invisible to any project-scoped query, and corrupt for
// any future join.
func TestSaveChatRecommendation_StoresProjectID(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	SaveChatRecommendation("sess-save-id", "/test", 42, "do the thing")

	// typeof() is the point: an integer column holding a path reads back as
	// 'text', which a plain Scan into int64 would have hidden.
	var storedType string
	require.NoError(t, db.QueryRow(
		"SELECT typeof(project_id) FROM chat_recommendations WHERE session_id = ?", "sess-save-id",
	).Scan(&storedType))
	assert.Equal(t, "integer", storedType, "project_id must hold an id, not the path string")

	wantID, err := store.ProjectIDForPath("/test")
	require.NoError(t, err)
	var gotID int64
	require.NoError(t, db.QueryRow(
		"SELECT project_id FROM chat_recommendations WHERE session_id = ?", "sess-save-id",
	).Scan(&gotID))
	assert.Equal(t, wantID, gotID, "the recommendation must be attributed to the project's id")
}

// --- SaveChatRecommendation error path ---

func TestSaveChatRecommendation_DBError(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	_, _ = db.Exec("DROP TABLE chat_recommendations")

	// Should not panic, just log and return.
	assert.NotPanics(t, func() {
		SaveChatRecommendation("sess-save-err", "/test", 23, "rec")
	})
}

// --- recentConversation ---

func TestRecentConversation_LoadError(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	_, _ = db.Exec("DROP TABLE chat_history")

	assert.Nil(t, recentConversation(context.Background(), "sess-rc-load-err", 5))
}

func TestRecentConversation_SkipsOtherRolesAndEmptyText(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-rc-skip"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (900, 1, 'user', 'hello', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (901, 1, 'assistant', '{\"blocks\":[{\"type\":\"text\",\"text\":\"reply\"}]}', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (902, 1, 'system', 'sysmsg', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (903, 1, 'user', '   ', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (904, 1, 'user', 'world', ?, 0)", sessionID)

	// system role (902) and empty-text user (903) are skipped; remaining
	// messages returned in chronological order.
	got := recentConversation(context.Background(), sessionID, 10)
	assert.Equal(t, []string{"hello", "reply", "world"}, got)
}

// --- recentConversation legacy-content fallback ---
//
// Legacy assistant messages whose content is not blocks JSON (plain text,
// broken JSON) used to be handled by assistantConclusion's ExtractPlainText
// pass-through. That function is gone; the fallback now lives in
// recentConversation, so these cases must still contribute context.

func TestRecentConversation_PlainTextAssistantFallback(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-rc-plain"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (910, 1, 'user', 'hi', ?, 0)", sessionID)
	// Plain-text assistant content (no blocks JSON) → ExtractPlainText fallback.
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (911, 1, 'assistant', 'plain reply', ?, 0)", sessionID)

	got := recentConversation(context.Background(), sessionID, 5)
	assert.Equal(t, []string{"hi", "plain reply"}, got)
}

func TestRecentConversation_BrokenJSONAssistantFallback(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-rc-broken"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (920, 1, 'user', 'hi', ?, 0)", sessionID)
	// Broken blocks JSON → parseMessageBlocks fails → rawAssistantBlocks returns
	// the DB content and the fallback ExtractPlainText keeps the original text.
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (921, 1, 'assistant', '{\"blocks\": broken', ?, 0)", sessionID)

	got := recentConversation(context.Background(), sessionID, 5)
	assert.Equal(t, []string{"hi", "{\"blocks\": broken"}, got)
}

// --- askQuestionText ---

func TestAskQuestionText_NonInteractiveToolSkipped(t *testing.T) {
	// PermissionApproval is excluded from summary cards entirely, so it never
	// reaches the cards.Tools loop; askQuestionText returns empty (no question).
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "PermissionApproval", ID: "t1", Input: map[string]any{}},
	}
	assert.Equal(t, "", askQuestionText(blocks))
}

func TestAskQuestionText_MissingQuestionsKey(t *testing.T) {
	// AskUserQuestion tool with no "questions" input → skipped.
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "AskUserQuestion", ID: "t1", Input: map[string]any{"foo": 1}},
	}
	assert.Equal(t, "", askQuestionText(blocks))
}

func TestAskQuestionText_MarshalError(t *testing.T) {
	// "questions" value cannot be marshaled → skipped.
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "AskUserQuestion", ID: "t1", Input: map[string]any{"questions": func() {}}},
	}
	assert.Equal(t, "", askQuestionText(blocks))
}

func TestAskQuestionText_UnmarshalError(t *testing.T) {
	// "questions" is a string, not a []AskQuestionCard → unmarshal fails → skipped.
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "AskUserQuestion", ID: "t1", Input: map[string]any{"questions": "not an array"}},
	}
	assert.Equal(t, "", askQuestionText(blocks))
}

func TestAskQuestionText_RendersOptions(t *testing.T) {
	// Renders question + options; options with empty label are skipped,
	// options with a description get "(desc)" appended.
	blocks := []model.ContentBlock{
		{
			Type: "card",
			Name: "ask",
			ID:   "t1",
			Input: map[string]any{
				"questions": []any{
					map[string]any{
						"id":       "q1",
						"question": "Pick one",
						"options": []any{
							map[string]any{"label": ""},
							map[string]any{"label": "Keep", "description": "keep it"},
							map[string]any{"label": "Drop"},
						},
					},
				},
			},
		},
	}
	expected := "\n[AI asks the user to choose]\nQuestion: Pick one\n- Keep (keep it)\n- Drop\n"
	assert.Equal(t, expected, askQuestionText(blocks))
}

// --- quickCommandList error path ---

func TestQuickCommandList_DBError(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	_, _ = db.Exec("DROP TABLE chat_quick_send")

	assert.Nil(t, quickCommandList("/test"))
}
