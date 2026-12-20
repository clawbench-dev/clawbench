package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardsettle"
	"clawbench/internal/service"
)

func TestServeCardActRecordsAnAction(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	seedCardMessage(t, env.ProjectDir, sessionID, "card-a")

	body := map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-a",
		"action":    "accept",
		"title":     "Proposal",
		"verb":      "complete",
		"payload":   map[string]any{"reason": "ok"},
	}
	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/act", body), env.ProjectDir)
	w := callHandler(ServeCardAct, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// The recorded phase follows the verb.
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "completed", resp[speechTypePhase])

	// The action really landed in card_settlements.
	settlements, err := cardsettle.GetCardSettlements(sessionID)
	require.NoError(t, err)
	got, ok := settlements["card-a"]
	require.True(t, ok, "action row missing: %+v", settlements)
	assert.Equal(t, "action", got.Kind)
	assert.Equal(t, "complete", got.Verb)
	assert.Equal(t, "accept", got.Tag)
	assert.Equal(t, "Proposal", got.Title)
	assert.Equal(t, "ok", got.Data["reason"])

	// An omitted verb means dismiss.
	seedCardMessage(t, env.ProjectDir, sessionID, "card-b")
	dismiss := map[string]any{"sessionId": sessionID, "cardId": "card-b", "action": "skip"}
	req = projectCookie(newRequest(t, http.MethodPost, "/api/cards/act", dismiss), env.ProjectDir)
	w = callHandler(ServeCardAct, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "dismissed", resp[speechTypePhase])
}

func TestServeCardActRejectsBadRequests(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Missing required fields.
	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/act", map[string]any{"sessionId": "s"}), env.ProjectDir)
	if w := callHandler(ServeCardAct, req); w.Code != http.StatusBadRequest {
		t.Fatalf("missing fields = %d", w.Code)
	}

	// Unknown verb.
	req = projectCookie(newRequest(t, http.MethodPost, "/api/cards/act", map[string]any{
		"sessionId": "s", "cardId": "c", "action": "a", "verb": "explode",
	}), env.ProjectDir)
	if w := callHandler(ServeCardAct, req); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown verb = %d", w.Code)
	}

	// A session that does not exist in this project.
	req = projectCookie(newRequest(t, http.MethodPost, "/api/cards/act", map[string]any{
		"sessionId": "nope", "cardId": "c", "action": "a",
	}), env.ProjectDir)
	if w := callHandler(ServeCardAct, req); w.Code != http.StatusNotFound {
		t.Fatalf("unknown session = %d", w.Code)
	}

	// Wrong method.
	if w := callHandler(ServeCardAct, newRequest(t, http.MethodGet, "/api/cards/act", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("get = %d", w.Code)
	}
}
