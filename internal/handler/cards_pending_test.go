package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardreq"
	"clawbench/internal/service"
)

func getCardPending(t *testing.T, projectPath, query string) *http.Response {
	t.Helper()
	req := projectCookie(newRequest(t, http.MethodGet, "/api/cards/pending?"+query, nil), projectPath)
	w := callHandler(ServeCardPending, req)
	return w.Result()
}

// 会话里等待作答的卡片：确认卡的内容（标题、详情、选项）原样给出来，弹层拿它画。
func TestServeCardPendingListsWaitingCards(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)

	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	cardID, _, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID,
		Tag:       "confirm",
		Title:     "删除任务",
		Detail:    "任务「每日备份」每天 18:00",
		Data: map[string]any{
			"title":  "删除任务",
			"detail": "任务「每日备份」每天 18:00",
			"options": []any{
				map[string]any{"id": "allow", "label": "允许", "kind": "allow_once"},
				map[string]any{"id": "deny", "label": "拒绝", "kind": "reject_once"},
			},
		},
		Channel:   "waiter",
		ExpiresAt: time.Now().Add(2 * time.Minute),
	})
	require.NoError(t, err)

	resp := getCardPending(t, env.ProjectDir, "session_id="+sessionID)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body struct {
		Cards []map[string]any `json:"cards"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Len(t, body.Cards, 1)
	assert.Equal(t, cardID, body.Cards[0]["cardId"])
	assert.Equal(t, "confirm", body.Cards[0]["tag"])
	assert.Equal(t, "删除任务", body.Cards[0]["title"])
	assert.Equal(t, "任务「每日备份」每天 18:00", body.Cards[0]["detail"])
	assert.Equal(t, "waiter", body.Cards[0]["channel"])
	assert.NotZero(t, body.Cards[0]["expiresAt"], "the overlay draws a countdown from it")

	// 结清之后列表为空（卡片不再等待）。
	require.NoError(t, cardreq.Default().Settle(sessionID, cardID, nil))
	resp = getCardPending(t, env.ProjectDir, "session_id="+sessionID)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body.Cards = nil
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Empty(t, body.Cards)
}

func TestServeCardPendingRejectsBadRequests(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// 缺 session_id → 400
	req := projectCookie(newRequest(t, http.MethodGet, "/api/cards/pending", nil), env.ProjectDir)
	rec := callHandler(ServeCardPending, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 会话不属于当前项目 → 404（不泄露别的项目有没有这个会话）
	req = projectCookie(newRequest(t, http.MethodGet, "/api/cards/pending?session_id=nope", nil), env.ProjectDir)
	rec = callHandler(ServeCardPending, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// 方法不对 → 405
	r := httptest.NewRequest(http.MethodPost, "/api/cards/pending?session_id=x", http.NoBody)
	rec = httptest.NewRecorder()
	ServeCardPending(rec, r)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}
