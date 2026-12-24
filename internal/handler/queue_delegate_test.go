package handler

import (
	"context"
	"net/http"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/service"

	"github.com/stretchr/testify/require"
)

func TestQueueDelegateActions(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	const sid = "queue-delegate"
	createQueueSession(t, env, sid)
	_, running := service.TryClaimSessionRun(sid)
	require.True(t, running)
	defer service.FinishSessionRun(sid)
	defer service.GetAndClearCancelReason(sid)
	turn, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.RegisterSessionTurnCancel(sid, cancel)
	defer service.UnregisterSessionTurnCancel(sid)
	previous := service.SetInjectMidTurnForTest(func(context.Context, string, string, string, string, string) ai.MidTurnInjectResult {
		t.Fatal("internal delivery reached the injector")
		return ai.MidTurnInjectResult{}
	})
	defer service.SetInjectMidTurnForTest(previous)

	request := func(handler http.HandlerFunc, method, path string, body any, status int) string {
		t.Helper()
		req := newRequest(t, method, "/api/ai/queue"+path, body)
		resp := callHandler(handler, withProjectCookie(req, env.ProjectDir))
		require.Equal(t, status, resp.Code, resp.Body.String())
		return resp.Body.String()
	}
	const query = "?session_id=" + sid
	const internal = query + "&queueId=internal"
	_, err := service.AddQueuedMessage(env.ProjectDir, "claude", sid, "private result", nil, "internal", "", "delegate")
	require.NoError(t, err)
	require.JSONEq(t, `{"queue":[]}`, request(QueueHandler, http.MethodGet, query, nil, http.StatusOK))
	request(QueueInterruptHandler, http.MethodPost, "/interrupt"+internal, nil, http.StatusConflict)
	require.NoError(t, turn.Err())

	_, err = service.AddQueuedMessage(env.ProjectDir, "claude", sid, "next", nil, "user", "")
	require.NoError(t, err)
	request(QueueHandler, http.MethodPatch, query, map[string]string{"queueId": "internal", "message": "changed"}, http.StatusConflict)
	request(QueueHandler, http.MethodDelete, internal, nil, http.StatusConflict)
	request(QueueInjectHandler, http.MethodPost, "/inject"+internal, nil, http.StatusConflict)
	request(QueueInterruptHandler, http.MethodPost, "/interrupt"+internal, nil, http.StatusConflict)
	request(QueueMergeHandler, http.MethodPost, "/merge"+query, nil, http.StatusConflict)
	request(QueueReorderHandler, http.MethodPost, "/reorder"+query, map[string][]string{"queueIds": {"internal", "user"}}, http.StatusConflict)
	require.NoError(t, turn.Err())
	require.Equal(t, 2, service.GetQueuedCount(sid))
	request(QueueInterruptHandler, http.MethodPost, "/interrupt"+query+"&queueId=user", nil, http.StatusOK)
	require.ErrorIs(t, turn.Err(), context.Canceled)
	request(QueueHandler, http.MethodDelete, query, nil, http.StatusOK)
	require.Equal(t, 1, service.GetQueuedCount(sid))
	row, _, ok, err := service.ClaimNextAndMaterialize(sid)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "private result", row.Content)
}
