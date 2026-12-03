package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/cardkit"
	"clawbench/internal/model"
)

func withCardRegistry(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	appDir := filepath.Join(root, "task-card")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"task-card","name":"Task card","kind":"frontend",
		"capabilities":["card.read"],
		"card":{
			"tag":"scheduled-task","title":"Task","fallback":"Task #{{id}}",
			"attributes":[{"name":"id","required":true,"type":"number"}],
			"prompt":"emit <scheduled-task id=\"1\" />","promptScope":"command:cb-task",
			"dataSource":"task"
		}
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := apphost.NewRegistry(root)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() {
		SetAppHost(nil)
		cardkit.ResetForTest()
	})
}

func TestServeAppCardsRequiresHost(t *testing.T) {
	SetAppHost(nil)
	rec := httptest.NewRecorder()
	ServeAppCards(rec, httptest.NewRequest(http.MethodGet, "/api/apps/_cards", http.NoBody))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestServeAppCardsListsDeclarations(t *testing.T) {
	withCardRegistry(t)
	rec := httptest.NewRecorder()
	ServeAppCards(rec, httptest.NewRequest(http.MethodGet, "/api/apps/_cards", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Cards []cardkit.Spec `json:"cards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Cards) != 1 || body.Cards[0].Tag != "scheduled-task" || body.Cards[0].App != "task-card" {
		t.Fatalf("cards = %+v", body.Cards)
	}
	// The prompt is server-side only; it must not leak to the browser.
	if body.Cards[0].Prompt != "" {
		t.Fatal("prompt leaked into the client payload")
	}
}

func TestServeInvokeCardReadValidatesPayload(t *testing.T) {
	withCardRegistry(t)
	cases := []struct {
		name    string
		payload string
		want    int
	}{
		{"missing card", `{"id":"1"}`, http.StatusBadRequest},
		{"missing id", `{"card":"scheduled-task"}`, http.StatusBadRequest},
		{"unknown source", `{"card":"nope","id":"1"}`, http.StatusNotFound},
		{"bad id", `{"card":"scheduled-task","id":"abc"}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/apps/x/invoke", http.NoBody)
			req.AddCookie(&http.Cookie{
				Name:  model.ScopedCookieName("clawbench_project"),
				Value: url.QueryEscape("/project"),
			})
			rec := httptest.NewRecorder()
			var body struct {
				Card string `json:"card"`
				ID   string `json:"id"`
			}
			_ = json.Unmarshal([]byte(c.payload), &body)
			serveCardRead(&appCall{Response: rec, Request: req}, projectOf(req), body.Card, body.ID)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, c.want, rec.Body.String())
			}
		})
	}
}

func TestServeInvokeCardReadRequiresProject(t *testing.T) {
	withCardRegistry(t)
	req := httptest.NewRequest(http.MethodPost, "/api/apps/x/invoke", http.NoBody)
	rec := httptest.NewRecorder()
	var body struct {
		Card string `json:"card"`
		ID   string `json:"id"`
	}
	_ = json.Unmarshal([]byte(`{"card":"scheduled-task","id":"1"}`), &body)
	serveCardRead(&appCall{Response: rec, Request: req}, "", body.Card, body.ID)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 without a project", rec.Code)
	}
}

func TestServeAppCardsIncludesHostedReadPath(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"todo-app","name":"Todo","kind":"hosted","command":["true"],"healthPath":"/healthz",
		"card":{
			"tag":"todo","title":"Todo","fallback":"Todo #{{id}}",
			"attributes":[{"name":"id","required":true,"type":"number"}],
			"readPath":"/api/todos/{{id}}",
			"prompt":"emit <todo id=\"1\" />","promptScope":"command:cb-todo"
		}
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := apphost.NewRegistry(root)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() {
		SetAppHost(nil)
		cardkit.ResetForTest()
	})

	rec := httptest.NewRecorder()
	ServeAppCards(rec, httptest.NewRequest(http.MethodGet, "/api/apps/_cards", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Cards []cardkit.Spec `json:"cards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Cards) != 1 {
		t.Fatalf("cards = %+v", body.Cards)
	}
	if body.Cards[0].Kind != "hosted" || body.Cards[0].ReadPath != "/api/todos/{{id}}" {
		t.Fatalf("card = %+v", body.Cards[0])
	}
}

func TestServeAppCardsIncludesHostedReadPath(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"todo-app","name":"Todo","kind":"hosted","command":["true"],"healthPath":"/healthz",
		"card":{
			"tag":"todo","title":"Todo","fallback":"Todo #{{id}}",
			"attributes":[{"name":"id","required":true,"type":"number"}],
			"readPath":"/api/todos/{{id}}",
			"prompt":"emit <todo id=\"1\" />","promptScope":"command:cb-todo"
		}
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := apphost.NewRegistry(root)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() {
		SetAppHost(nil)
		cardkit.ResetForTest()
	})

	rec := httptest.NewRecorder()
	ServeAppCards(rec, httptest.NewRequest(http.MethodGet, "/api/apps/_cards", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Cards []cardkit.Spec `json:"cards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Cards) != 1 {
		t.Fatalf("cards = %+v", body.Cards)
	}
	if body.Cards[0].Kind != "hosted" || body.Cards[0].ReadPath != "/api/todos/{{id}}" {
		t.Fatalf("card = %+v", body.Cards[0])
	}
}
