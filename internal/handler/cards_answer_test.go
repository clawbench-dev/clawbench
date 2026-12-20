package handler

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardreq"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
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
	// Pin the server language so the assembled answer reads the zh wording.
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })
	// Mark the session busy so the answer message queues instead of starting a
	// real turn (a live model call has no place in a handler test).
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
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

	// The answer went out as a user message through the ordinary send entry:
	// with the session busy it is queued, and the text is the assembled wording.
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	require.Len(t, queued, 1, "the answer must be sent as a user message")
	assert.Contains(t, queued[0].Text, "选哪个")
	assert.Contains(t, queued[0].Text, "答：A")
}

// A confirm card's channel is "waiter": answering it must not send a chat
// message (the waiting caller is the consumer).
func TestServeCardAnswerConfirmDoesNotSendMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)
	confirmData := map[string]any{
		"title": "删除任务",
		"options": []any{
			map[string]any{"id": "allow", "label": "允许"},
			map[string]any{"id": "deny", "label": "拒绝"},
		},
	}
	cardID, _, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID, CardID: "card-req-c1", Tag: "confirm",
		Title: "删除任务", Data: confirmData, Channel: cardreqStateWaiter,
	})
	require.NoError(t, err)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"allow"}}},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a waiter card must not send a chat message")
}

// An `ask` card can be registered on the waiter channel too (a blocking ACP
// form elicitation): its declaration says channel "message", but the instance
// is a waiter card, so answering it must WAKE the caller — not also send the
// text as a user message. The channel is read from the instance, not the spec.
func TestServeCardAnswerWaiterAskCardAwakesCallerOnly(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	askData := map[string]any{"questions": []any{map[string]any{
		"id": "q0", "question": "部署方式", "multiSelect": false,
		"options": []any{map[string]any{"label": "Docker"}, map[string]any{"label": "二进制"}},
	}}}
	cardID, outcome, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID, CardID: "elic_1", Tag: "ask",
		Title: "部署方式", Data: askData, Channel: "waiter",
	})
	require.NoError(t, err)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "q0", "selected": []string{"Docker"}}},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// The waiter receives the answer...
	select {
	case res := <-outcome:
		assert.Equal(t, cardreq.StateSettled, res.State)
		require.Len(t, res.Answers, 1)
		assert.Equal(t, []string{"Docker"}, res.Answers[0].Selected)
	default:
		t.Fatal("the waiter must be woken by the answer")
	}
	// ...and no user message is sent (it would queue behind the blocked turn).
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a waiter ask card must not send a chat message")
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
