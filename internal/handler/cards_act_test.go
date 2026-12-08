package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
)

func TestServeCardActRecordsADecision(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// The fixture schema predates the card-decision table; create it here.
	_, err := env.OrigDB.Exec(`CREATE TABLE IF NOT EXISTS card_decisions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL,
		card_id TEXT NOT NULL,
		action TEXT NOT NULL,
		title TEXT NOT NULL DEFAULT '',
		phase TEXT NOT NULL,
		data TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		notified_at DATETIME
	);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_card_decision_card ON card_decisions(session_id, card_id);`)
	require.NoError(t, err)

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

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

	// Reading back through the decisions endpoint returns it.
	get := projectCookie(newRequest(t, http.MethodGet, "/api/cards/decisions?session_id="+sessionID, nil), env.ProjectDir)
	w = callHandler(ServeCardDecisions, get)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list struct {
		Decisions map[string]struct {
			Action string `json:"action"`
			Phase  string `json:"phase"`
		} `json:"decisions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Equal(t, "accept", list.Decisions["card-a"].Action)

	// An omitted verb means dismiss.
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

	// Decisions without a session id.
	req = projectCookie(newRequest(t, http.MethodGet, "/api/cards/decisions", nil), env.ProjectDir)
	if w := callHandler(ServeCardDecisions, req); w.Code != http.StatusBadRequest {
		t.Fatalf("no session = %d", w.Code)
	}
	// Decisions for an unknown session.
	req = projectCookie(newRequest(t, http.MethodGet, "/api/cards/decisions?session_id=nope", nil), env.ProjectDir)
	if w := callHandler(ServeCardDecisions, req); w.Code != http.StatusNotFound {
		t.Fatalf("unknown session decisions = %d", w.Code)
	}
}
