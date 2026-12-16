package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/ws"
	"github.com/stretchr/testify/assert"
)

func setupRecommendTest(t *testing.T) (*ws.ClientSubscription, func()) {
	db, teardown := setupTestDBForRecommend(t)
	_ = db

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "recommend-client", "")

	cleanup := func() {
		ws.SetManagerForTest(nil)
		teardown()
		model.ConfigInstance = model.Config{}
	}
	return sub, cleanup
}

func TestTriggerChatRecommendation_Disabled(t *testing.T) {
	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	model.ConfigInstance = model.Config{} // RecommendEnabled = false
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "https://example.com", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid

	blocks := []model.ContentBlock{{Type: "text", Text: "conclusion here"}}
	triggerChatRecommendation(context.Background(), "sess-rec-disabled", "/test", 11, blocks)

	if evts := sub.GetBufferedEvents(); len(evts) != 0 {
		t.Fatalf("expected no events when recommend disabled, got %d", len(evts))
	}
}

func TestTriggerChatRecommendation_NoHelperModel(t *testing.T) {
	sub, cleanup := setupRecommendTest(t)
	defer cleanup()

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecommendEnabled = true // no helper_model base_url

	blocks := []model.ContentBlock{{Type: "text", Text: "conclusion here"}}
	triggerChatRecommendation(context.Background(), "sess-rec-noai", "/test", 12, blocks)

	if evts := sub.GetBufferedEvents(); len(evts) != 0 {
		t.Fatalf("expected no events without helper_model, got %d", len(evts))
	}
}

func TestTriggerChatRecommendation_EmitsEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Continue by running the tests."}}]}`))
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

	blocks := []model.ContentBlock{{Type: "text", Text: "The build passed."}}
	triggerChatRecommendation(context.Background(), "sess-rec-emit", "/test", 13, blocks)

	evts := sub.GetBufferedEvents()
	if len(evts) != 1 {
		t.Fatalf("expected 1 chat_recommendation event, got %d", len(evts))
	}
	assert.Equal(t, "chat_recommendation", evts[0].Event)
	data, ok := evts[0].Data.(ws.ChatRecommendationData)
	if !ok {
		t.Fatalf("unexpected data type: %T", evts[0].Data)
	}
	assert.Equal(t, "sess-rec-emit", data.SessionID)
	assert.Equal(t, int64(13), data.MessageID)
	assert.Equal(t, "Continue by running the tests.", data.Recommendation)
}

func TestTriggerChatRecommendation_EmptyConclusion(t *testing.T) {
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

	// No text blocks → empty conclusion → no call, no event
	triggerChatRecommendation(context.Background(), "sess-rec-empty", "/test", 14, nil)

	if evts := sub.GetBufferedEvents(); len(evts) != 0 {
		t.Fatalf("expected no events for empty conclusion, got %d", len(evts))
	}
}

func TestRecentConversation_LimitsAndOrders(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-rec-ctx"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (300, 1, 'user', 'first', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (301, 1, 'assistant', '{\"blocks\":[{\"type\":\"text\",\"text\":\"reply1\"}]}', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (302, 1, 'user', 'second', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (303, 1, 'user', 'third', ?, 0)", sessionID)

	got := recentConversation(context.Background(), sessionID, 3)
	// Most recent 3 messages: user "third", user "second", assistant conclusion "reply1"
	assert.Equal(t, []string{"reply1", "second", "third"}, got, "should return the most recent n messages in chronological order")

	gotAll := recentConversation(context.Background(), sessionID, 0)
	assert.Len(t, gotAll, 0, "n<=0 should return no context")
}

// TestRecentConversation_ReadsRawConclusionFromStrippedMessage is a regression
// test: once an assistant message has a reading summary, GetMessagesBySessionID
// returns its content as an empty {"blocks":[]} view. recentConversation must
// fall back to the DB raw content so the recommendation LLM still sees the
// assistant's real conclusion instead of nothing.
func TestRecentConversation_ReadsRawConclusionFromStrippedMessage(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()

	sessionID := "sess-rec-stripped-ctx"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (400, 1, 'user', 'please fix', ?, 0)", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (401, 1, 'assistant', '{\"blocks\":[{\"type\":\"text\",\"text\":\"Fixed. Run the tests to confirm.\"},{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{\"command\":\"go test\"}}]}', ?, 0)", sessionID)

	got := recentConversation(context.Background(), sessionID, 2)
	// The assistant conclusion (text after the last tool_use → no trailing text,
	// falls back to the longest text block) must be present, not skipped as empty.
	assert.Equal(t, []string{"please fix", "Fixed. Run the tests to confirm."}, got,
		"recentConversation must read the raw conclusion of a summary-stripped assistant message")
}

func TestSaveAndLatestChatRecommendation(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()
	_ = db

	// Persist then read back the recommendation for its exact message.
	SaveChatRecommendation("sess-rec-persist", "/test", 201, "first rec")
	SaveChatRecommendation("sess-rec-persist", "/test", 202, "second rec")

	assert.Equal(t, "second rec", LatestChatRecommendation(context.Background(), "sess-rec-persist", 202))
	assert.Equal(t, "first rec", LatestChatRecommendation(context.Background(), "sess-rec-persist", 201))
	assert.Equal(t, "", LatestChatRecommendation(context.Background(), "no-such-session", 202))
}

func TestLatestChatRecommendation_RejectsStaleMessage(t *testing.T) {
	db, teardown := setupTestDBForRecommend(t)
	defer teardown()
	_ = db

	// A recommendation generated for an earlier reply (message 301) must not be
	// returned when the client asks about the current reply (message 302).
	SaveChatRecommendation("sess-rec-stale", "/test", 301, "old recommendation")
	SaveChatRecommendation("sess-rec-stale", "/test", 302, "new recommendation")

	// Asking for the older message returns its own value...
	assert.Equal(t, "old recommendation", LatestChatRecommendation(context.Background(), "sess-rec-stale", 301))
	// ...and a message with no recommendation yet returns empty (no stale leak).
	assert.Equal(t, "", LatestChatRecommendation(context.Background(), "sess-rec-stale", 303))
}

// TestTriggerChatRecommendation_SurvivesSummaryStrippedContent is a regression
// test for the bug where recommendations silently stopped firing: GetMessagesBySessionID
// strips the blocks of any assistant message that already has a reading summary
// (summarizeContentForView replaces them with {"blocks":[]}). triggerChatSummarization
// used that stripped content to parse the last assistant message's blocks, so once a
// reply had a summary, every later recommendation parse yielded zero blocks and the
// len(blocks) > 0 guard skipped the recommendation forever.
func TestTriggerChatRecommendation_SurvivesSummaryStrippedContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Run the full test suite."}}]}`))
	}))
	defer srv.Close()

	db, teardown := setupTestDBForRecommend(t)
	defer teardown()
	_ = db

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "recommend-stripped", "")

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecommendEnabled = true
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	defer func() { model.ConfigInstance = model.Config{} }()

	sessionID := "sess-rec-stripped"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec(
		"INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (401, 1, 'assistant', '{\"blocks\":[{\"type\":\"text\",\"text\":\"The build passed.\"},{\"type\":\"text\",\"text\":\"Now verify the fix.\"}]}', ?, 0)",
		sessionID,
	)

	triggerPostTurnRecommendation(context.Background(), sessionID)

	// The recommendation runs in an async goroutine. Wait until it persists its
	// result (SaveChatRecommendation) before inspecting buffered WS events.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		if rec := LatestChatRecommendation(ctx, sessionID, 401); rec != "" {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("expected the async recommendation goroutine to persist its result")
		}
		time.Sleep(20 * time.Millisecond)
	}

	evts := sub.GetBufferedEvents()
	var recommendSeen bool
	for _, evt := range evts {
		if evt.Event != "chat_recommendation" {
			continue
		}
		recommendSeen = true
		data, ok := evt.Data.(ws.ChatRecommendationData)
		if !ok {
			t.Fatalf("unexpected data type: %T", evt.Data)
		}
		assert.Equal(t, sessionID, data.SessionID)
		assert.Equal(t, int64(401), data.MessageID)
		assert.Equal(t, "Run the full test suite.", data.Recommendation)
	}
	if !recommendSeen {
		t.Fatal("expected a chat_recommendation event even though the last assistant message already has a reading summary")
	}
}

// TestTriggerChatSummarization_RecommendSurvivesCancelledCtx is a regression
// test for the second half of the recommendation outage: triggerChatSummarization
// hands the session execution ctx to the recommendation goroutine, but the handler
// cancels that ctx as soon as the reply goroutine returns — killing the
// recommendation's LLM call (up to 60s) almost immediately. The goroutine must
// run on a detached context (context.WithoutCancel) so the recommendation still
// lands after the session stream has finished.
func TestTriggerChatSummarization_RecommendSurvivesCancelledCtx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Ship it."}}]}`))
	}))
	defer srv.Close()

	db, teardown := setupTestDBForRecommend(t)
	defer teardown()
	_ = db

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "recommend-cancelled-ctx", "")

	model.ConfigInstance = model.Config{}
	model.ConfigInstance.Chat.RecommendEnabled = true
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	defer func() { model.ConfigInstance = model.Config{} }()

	sessionID := "sess-rec-cancelctx"
	_, _ = db.Exec("INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, 1, 'claude', 't')", sessionID)
	_, _ = db.Exec("INSERT INTO chat_history (id, project_id, role, content, session_id, streaming) VALUES (411, 1, 'assistant', '{\"blocks\":[{\"type\":\"text\",\"text\":\"Done.\"}]}', ?, 0)", sessionID)

	// Simulate the handler having already cancelled the session ctx (its goroutine
	// returns and runs defer cancel() right after the reply stream finishes).
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	triggerPostTurnRecommendation(ctx, sessionID)

	// Wait for the detached goroutine to persist its recommendation.
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer waitCancel()
	for {
		if rec := LatestChatRecommendation(waitCtx, sessionID, 411); rec != "" {
			break
		}
		if waitCtx.Err() != nil {
			t.Fatal("expected the recommendation goroutine to survive a cancelled session ctx")
		}
		time.Sleep(20 * time.Millisecond)
	}

	var eventSeen bool
	for _, evt := range sub.GetBufferedEvents() {
		if evt.Event != "chat_recommendation" {
			continue
		}
		eventSeen = true
		if data, ok := evt.Data.(ws.ChatRecommendationData); ok {
			assert.Equal(t, "Ship it.", data.Recommendation)
		}
	}
	assert.True(t, eventSeen, "expected a chat_recommendation event despite the cancelled session ctx")
}
