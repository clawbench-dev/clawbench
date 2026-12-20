package handler

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardreq"
	"clawbench/internal/cardsettle"
	"clawbench/internal/service"
)

const askCardContent = `{"blocks":[{"type":"card","id":"card-ask-1","name":"ask","input":{"questions":[{"id":"q1","question":"选哪个","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]}]},"text":"等待你的回答"}]}`

func postCardAnswer(t *testing.T, projectPath string, body map[string]any) *http.Response {
	t.Helper()
	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/answer", body), projectPath)
	w := callHandler(ServeCardAnswer, req)
	return w.Result()
}

func TestServeCardAnswerSettlesAnAskCard(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessageWith(t, env.ProjectDir, sessionID, askCardContent)

	body := map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-ask-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	}
	resp := postCardAnswer(t, env.ProjectDir, body)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	settlements, err := cardsettle.GetCardSettlements(sessionID)
	require.NoError(t, err)
	s, ok := settlements["card-ask-1"]
	require.True(t, ok, "settlement missing: %+v", settlements)
	assert.Equal(t, "answer", s.Kind)
	assert.Equal(t, "settled", s.State)
	assert.Equal(t, "ask", s.Tag)
	require.Len(t, s.Answers, 1)
	assert.Equal(t, "q1", s.Answers[0].ID)
	assert.Equal(t, []string{"A"}, s.Answers[0].Selected)

	// A second submit is refused and leaves the first answer alone.
	body["answers"] = []map[string]any{{"id": "q1", "selected": []string{"B"}}}
	again := postCardAnswer(t, env.ProjectDir, body)
	assert.Equal(t, http.StatusConflict, again.StatusCode)

	got, ok := cardsettle.GetCardSettlement(sessionID, "card-ask-1")
	require.True(t, ok)
	assert.Equal(t, []string{"A"}, got.Answers[0].Selected)
}

func TestServeCardAnswerRejectsBadBatches(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessageWith(t, env.ProjectDir, sessionID, askCardContent)

	cases := []struct {
		name    string
		answers []map[string]any
	}{
		{"missing question", []map[string]any{}},
		{"unknown option", []map[string]any{{"id": "q1", "selected": []string{"C"}}}},
		{"wrong id", []map[string]any{{"id": "q2", "selected": []string{"A"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := postCardAnswer(t, env.ProjectDir, map[string]any{
				"sessionId": sessionID,
				"cardId":    "card-ask-1",
				"answers":   c.answers,
			})
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		})
	}
	// None of the rejected batches wrote a settlement.
	if _, ok := cardsettle.GetCardSettlement(sessionID, "card-ask-1"); ok {
		t.Fatal("a rejected answer wrote a settlement")
	}
}

func TestServeCardAnswerRejectsUnknownAndNonAnswerableCards(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessage(t, env.ProjectDir, sessionID, "card-todo-1") // a content card, not answerable

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "nope",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	resp = postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-todo-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// Missing fields.
	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/answer", map[string]any{"sessionId": sessionID}), env.ProjectDir)
	assert.Equal(t, http.StatusBadRequest, callHandler(ServeCardAnswer, req).Code)
	// Wrong method.
	assert.Equal(t, http.StatusMethodNotAllowed,
		callHandler(ServeCardAnswer, newRequest(t, http.MethodGet, "/api/cards/answer", nil)).Code)
}

func TestServeCardAnswerSettlesAPendingWaiterCard(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)

	// A blocking confirmation waiting in the registry (its block may not be
	// persisted yet).
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)
	confirmData := map[string]any{
		"title": "删除任务",
		"options": []any{
			map[string]any{"id": "allow", "label": "允许"},
			map[string]any{"id": "deny", "label": "拒绝"},
		},
	}
	cardID, outcome, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID,
		CardID:    "card-req-w1",
		Tag:       "confirm",
		Title:     "删除任务",
		Data:      confirmData,
		Channel:   cardreqStateWaiter,
	})
	require.NoError(t, err)
	require.Equal(t, "card-req-w1", cardID)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"allow"}}},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	select {
	case out := <-outcome:
		assert.Equal(t, "settled", out.State)
		require.Len(t, out.Answers, 1)
		assert.Equal(t, "allow", out.Answers[0].Selected[0])
	default:
		t.Fatal("the pending waiter received no outcome")
	}

	// The registry's event handler persisted the settlement.
	got, ok := cardsettle.GetCardSettlement(sessionID, cardID)
	require.True(t, ok)
	assert.Equal(t, "confirm", got.Tag)
	assert.Equal(t, "settled", got.State)

	// Answering again is a conflict (the card is no longer open).
	resp = postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"deny"}}},
	})
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

// cardreqStateWaiter is the channel value the registry stores for a blocking
// card; spelled out so the fixture does not depend on an unrelated constant.
const cardreqStateWaiter = "waiter"
