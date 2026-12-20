package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/cardsettle"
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

// seedCardMessage inserts an assistant message that owns the card id, so the
// session-ownership check passes the way it does after a real turn.
func seedCardMessage(t *testing.T, projectPath, sessionID, cardID string) {
	t.Helper()
	seedCardMessageWith(t, projectPath, sessionID, `{"blocks":[{"type":"card","id":"`+cardID+`","name":"todo","input":{"id":1},"text":"x"}]}`)
}

func seedCardMessageWith(t *testing.T, projectPath, sessionID, content string) {
	t.Helper()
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

	rec := postCardAct(t, env.ProjectDir, `{"sessionId":"`+sessionID+`","cardId":"card-1-1","action":"todo","title":"Buy milk"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "dismissed") {
		t.Fatalf("body = %s", rec.Body.String())
	}

	got, err := cardsettle.GetCardSettlements(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := got["card-1-1"]
	if !ok || s.Kind != "action" || s.Tag != "todo" || s.Verb != "dismiss" || s.Title != "Buy milk" {
		t.Fatalf("settlement = %+v, %v", s, ok)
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

	rec := postCardAct(t, env.ProjectDir, `{"sessionId":"`+sessionID+`","cardId":"card-1-1","action":"todo","verb":"complete"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "completed") {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}
