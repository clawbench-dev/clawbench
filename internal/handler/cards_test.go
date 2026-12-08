package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

func TestServeCardActValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"missing ids", `{"verb":"dismiss"}`, http.StatusBadRequest},
		{"unsupported verb", `{"sessionId":"s","cardId":"c","action":"a","verb":"approve"}`, http.StatusBadRequest},
		{"no project", `{"sessionId":"s","cardId":"c","action":"a","verb":"dismiss"}`, http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/cards/act", strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			ServeCardAct(rec, req)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, c.want, rec.Body.String())
			}
		})
	}
}

func TestServeCardDecisionsValidation(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeCardDecisions(rec, httptest.NewRequest(http.MethodGet, "/api/cards/decisions", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing session_id: status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	ServeCardDecisions(rec, httptest.NewRequest(http.MethodGet, "/api/cards/decisions?session_id=s", http.NoBody))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no project: status = %d", rec.Code)
	}
}

// seedCardMessage inserts an assistant message that owns the card id, so the
// session-ownership check passes the way it does after a real turn.
func seedCardMessage(t *testing.T, projectPath, sessionID, cardID string) {
	t.Helper()
	content := `{"blocks":[{"type":"card","id":"` + cardID + `","name":"todo","input":{"id":1},"text":"x"}]}`
	if _, err := store.WriteExec(
		`INSERT INTO chat_history (project_id, role, content, backend, session_id) VALUES ((SELECT id FROM projects WHERE path = ?), 'assistant', ?, 'builtin', ?)`,
		projectPath, content, sessionID,
	); err != nil {
		t.Fatalf("seed card message: %v", err)
	}
}

func postCardAct(t *testing.T, projectPath, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/cards/act", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req, projectPath)
	rec := httptest.NewRecorder()
	ServeCardAct(rec, req)
	return rec
}

func TestServeCardActDefaultsToDismiss(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Card", "claude", "", "default", "chat")
	if err != nil {
		t.Fatal(err)
	}
	seedCardMessage(t, env.ProjectDir, sessionID, "card-1-1")
	if _, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS card_decisions (
		session_id TEXT NOT NULL, card_id TEXT NOT NULL, action TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '', phase TEXT NOT NULL, data TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP, notified_at DATETIME,
		UNIQUE(session_id, card_id))`); err != nil {
		t.Fatal(err)
	}

	rec := postCardAct(t, env.ProjectDir, `{"sessionId":"`+sessionID+`","cardId":"card-1-1","action":"todo","title":"Buy milk"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "dismissed") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestServeCardActAcceptsComplete(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "Card", "claude", "", "default", "chat")
	if err != nil {
		t.Fatal(err)
	}
	seedCardMessage(t, env.ProjectDir, sessionID, "card-1-1")
	if _, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS card_decisions (
		session_id TEXT NOT NULL, card_id TEXT NOT NULL, action TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '', phase TEXT NOT NULL, data TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP, notified_at DATETIME,
		UNIQUE(session_id, card_id))`); err != nil {
		t.Fatal(err)
	}

	rec := postCardAct(t, env.ProjectDir, `{"sessionId":"`+sessionID+`","cardId":"card-1-1","action":"todo","verb":"complete"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "completed") {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}
