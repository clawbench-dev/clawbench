package handler

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardsettle"
	"clawbench/internal/service"
)

func TestServeCardActRecordErrorIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessage(t, env.ProjectDir, sessionID, "card-err")

	if _, err := env.OrigDB.Exec("DROP TABLE card_settlements"); err != nil {
		t.Fatalf("drop card_settlements: %v", err)
	}

	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/act", map[string]any{
		"sessionId": sessionID, "cardId": "card-err", "action": "accept",
	}), env.ProjectDir)
	w := callHandler(ServeCardAct, req)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "cannot record card action")
}

func TestServeCardPendingRequiresProject(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/cards/pending?session_id=s", nil)
	w := callHandler(ServeCardPending, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeCardAnswerClosedBlockStates(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)

	cases := []struct {
		state string
		want  string
	}{
		{"expired", "card has expired"},
		{"cancelled", "card has been cancelled"},
		{"settled", "card is already settled"},
		{"custom", "card is no longer open"},
	}
	for _, c := range cases {
		t.Run(c.state, func(t *testing.T) {
			seedCardMessageWith(t, env.ProjectDir, sessionID,
				`{"blocks":[{"type":"card","id":"card-state-`+c.state+`","name":"ask","state":"`+c.state+`",`+
					`"input":{"questions":[{"id":"q1","question":"选哪个","multiSelect":false,"options":[{"label":"A"}]}]},`+
					`"text":"等待你的回答"}]}`)
			resp := postCardAnswer(t, env.ProjectDir, map[string]any{
				"sessionId": sessionID,
				"cardId":    "card-state-" + c.state,
				"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
			})
			assert.Equal(t, http.StatusConflict, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Contains(t, string(body), c.want)
		})
	}
}

func TestServeCardAnswerOpenStateBlockIsAnswerable(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	seedCardMessageWith(t, env.ProjectDir, sessionID,
		`{"blocks":[{"type":"card","id":"card-open-1","name":"ask","state":"open",`+
			`"input":{"questions":[{"id":"q1","question":"选哪个","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]}]},`+
			`"text":"等待你的回答"}]}`)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-open-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestServeCardAnswerSettlementWithoutBlockIsConflict(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)

	inserted, err := cardsettle.SettleCardAnswer(sessionID, "card-orphan", "ask", "t", nil, "settled")
	require.NoError(t, err)
	require.True(t, inserted)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-orphan",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "card is no longer open")
}

func TestServeCardAnswerSettleInsertErrorIs500(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	seedCardMessageWith(t, env.ProjectDir, sessionID, askCardContent)

	if _, err := env.OrigDB.Exec("DROP TABLE card_settlements"); err != nil {
		t.Fatalf("drop card_settlements: %v", err)
	}

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-ask-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "cannot record card answer")
}
