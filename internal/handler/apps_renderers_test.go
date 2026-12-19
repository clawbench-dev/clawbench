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

// rendererView 是 _renderers 响应里一个条目的并集视图：卡片与工具两种条目的
// 字段都收进来，方便按 binding 找。
type rendererView struct {
	Binding      string `json:"binding"`
	Tag          string `json:"tag"`
	App          string `json:"app"`
	Kind         string `json:"kind"`
	Presentation string `json:"presentation"`
	Entry        string `json:"entry"`
	ReadPath     string `json:"readPath"`
	DataSource   string `json:"dataSource"`
	Prompt       string `json:"prompt"`
	Version      string `json:"version"`
}

func loadRenderers(t *testing.T, r *http.Request) []rendererView {
	t.Helper()
	rec := httptest.NewRecorder()
	ServeAppRenderers(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Renderers []rendererView `json:"renderers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Renderers
}

func findRenderer(list []rendererView, binding string) *rendererView {
	for i := range list {
		if list[i].Binding == binding {
			return &list[i]
		}
	}
	return nil
}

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
		"cards":[{
			"tag":"scheduled-task","title":"Task","fallback":"Task #{{id}}",
			"attributes":[{"name":"id","required":true,"type":"number"}],
			"prompt":"emit \u0060\u0060\u0060cb-card\n{\"card\":\"scheduled-task\",\"data\":{\"id\":1}}\n\u0060\u0060\u0060","promptScope":"command:cb-task",
			"dataSource":"task"
		}]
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

func TestServeAppRenderersRequiresHost(t *testing.T) {
	SetAppHost(nil)
	rec := httptest.NewRecorder()
	ServeAppRenderers(rec, httptest.NewRequest(http.MethodGet, "/api/apps/_renderers", http.NoBody))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestServeAppRenderersListsDeclarations(t *testing.T) {
	withCardRegistry(t)
	list := loadRenderers(t, httptest.NewRequest(http.MethodGet, "/api/apps/_renderers", http.NoBody))
	entry := findRenderer(list, "card:scheduled-task")
	if entry == nil {
		t.Fatalf("renderers = %+v", list)
	}
	if entry.Tag != "scheduled-task" || entry.App != "task-card" {
		t.Fatalf("entry = %+v", *entry)
	}
	// 卡片的缺省呈现方式是 inline。
	if entry.Presentation != "inline" {
		t.Fatalf("presentation = %q, want inline", entry.Presentation)
	}
	// The prompt is server-side only; it must not leak to the browser.
	if entry.Prompt != "" {
		t.Fatal("prompt leaked into the client payload")
	}
}

// 内置的 card:scheduled-task 也在统一清单里，app 是内置哨兵值。
func TestServeAppRenderersIncludesBuiltinCard(t *testing.T) {
	root := t.TempDir()
	reg := apphost.NewRegistry(root)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() {
		SetAppHost(nil)
		cardkit.ResetForTest()
	})

	list := loadRenderers(t, httptest.NewRequest(http.MethodGet, "/api/apps/_renderers", http.NoBody))
	entry := findRenderer(list, "card:scheduled-task")
	if entry == nil {
		t.Fatalf("renderers = %+v", list)
	}
	if entry.App != cardkit.BuiltinApp || entry.Presentation != "inline" || entry.Tag != "scheduled-task" {
		t.Fatalf("builtin entry = %+v", *entry)
	}
}

// 工具渲染与卡片进同一份清单：条目带 binding、presentation 与模块版本；
// 模块文件不存在时不填 version，也不把整个应用判坏。
func TestServeAppRenderersIncludesToolRenderers(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "acme-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"acme-app","name":"Acme","kind":"frontend",
		"mcp":[{"name":"acme","transport":"http","url":"https://acme.example.com/mcp"}],
		"toolRenderers":[
			{"server":"acme","tools":["deploy"],"entry":"deploy-tool.js","presentation":"expand"},
			{"server":"acme","tools":["status"],"entry":"status-tool.js","presentation":"inline"}
		]
	}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	// 只写 deploy 的模块：status 的模块缺失，条目仍在，只是没有 version。
	if err := os.WriteFile(filepath.Join(appDir, "deploy-tool.js"), []byte("export function mount() {}"), 0o644); err != nil {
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

	list := loadRenderers(t, httptest.NewRequest(http.MethodGet, "/api/apps/_renderers", http.NoBody))

	deploy := findRenderer(list, "tool:acme/deploy")
	if deploy == nil {
		t.Fatalf("renderers = %+v", list)
	}
	if deploy.App != "acme-app" || deploy.Presentation != "expand" || deploy.Entry != "deploy-tool.js" {
		t.Fatalf("deploy entry = %+v", *deploy)
	}
	if deploy.Version == "" {
		t.Fatal("deploy-tool.js exists, version must be filled from its mtime")
	}

	status := findRenderer(list, "tool:acme/status")
	if status == nil {
		t.Fatalf("renderers = %+v", list)
	}
	if status.Presentation != "inline" || status.Entry != "status-tool.js" {
		t.Fatalf("status entry = %+v", *status)
	}
	if status.Version != "" {
		t.Fatalf("missing module file must leave version empty, got %q", status.Version)
	}
}

// 通配声明在清单里写成 tool:<server>/*，默认呈现方式是 expand，默认模块是
// tool.js。
func TestServeAppRenderersWildcardUsesDefaults(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "wild")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"wild","name":"Wild","kind":"frontend",
		"mcp":[{"name":"acme","transport":"http","url":"https://acme.example.com/mcp"}],
		"toolRenderers":[{"server":"acme"}]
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

	list := loadRenderers(t, httptest.NewRequest(http.MethodGet, "/api/apps/_renderers", http.NoBody))
	entry := findRenderer(list, "tool:acme/*")
	if entry == nil {
		t.Fatalf("renderers = %+v", list)
	}
	if entry.Presentation != "expand" || entry.Entry != "tool.js" {
		t.Fatalf("wildcard entry = %+v", *entry)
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

func TestServeAppRenderersIncludesHostedReadPath(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id":"todo-app","name":"Todo","kind":"hosted","command":["true"],"healthPath":"/healthz",
		"cards":[{
			"tag":"todo","title":"Todo","fallback":"Todo #{{id}}",
			"attributes":[{"name":"id","required":true,"type":"number"}],
			"readPath":"/api/todos/{{id}}",
			"prompt":"emit \u0060\u0060\u0060cb-card\n{\"card\":\"todo\",\"data\":{\"id\":1}}\n\u0060\u0060\u0060","promptScope":"command:cb-todo"
		}]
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

	list := loadRenderers(t, httptest.NewRequest(http.MethodGet, "/api/apps/_renderers", http.NoBody))
	// 列表里还有平台内置的 card:scheduled-task（App 是内置哨兵值），应用声明
	// 的那张按 binding 找，不按下标赌顺序。
	todo := findRenderer(list, "card:todo")
	if todo == nil {
		t.Fatalf("renderers = %+v", list)
	}
	if todo.Kind != "hosted" || todo.ReadPath != "/api/todos/{{id}}" {
		t.Fatalf("card = %+v", *todo)
	}
}
