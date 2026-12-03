package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseTodoLines(t *testing.T) {
	content := "# 待办\n\n- [ ] 买牛奶\n- [x] 写周报\n* [ ] 倒垃圾\n- 普通条目\n不是列表\n"
	got := parseTodoLines(content)
	want := []struct {
		title string
		done  bool
	}{
		{"买牛奶", false},
		{"写周报", true},
		{"倒垃圾", false},
		{"普通条目", false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Title != w.title || got[i].Done != w.done {
			t.Fatalf("item %d = %+v, want %q done=%v", i, got[i], w.title, w.done)
		}
	}
}

func TestRenderExport(t *testing.T) {
	md := renderExport([]Todo{{Title: "买牛奶"}, {Title: "写周报", Done: true}})
	if !strings.Contains(md, "# 待办") || !strings.Contains(md, "- [ ] 买牛奶") || !strings.Contains(md, "- [x] 写周报") {
		t.Fatalf("export = %q", md)
	}
}

func TestCapabilityHandlersAgainstPlatform(t *testing.T) {
	t.Setenv("APP_WORKSPACE", t.TempDir())
	project := "/tmp/todo-project"

	var calls []string
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/apps/_ask":
			_, _ = w.Write([]byte(`{"text":"先做买牛奶"}`))
		case "/api/apps/_read":
			_, _ = w.Write([]byte(`{"content":"- [ ] 买牛奶\n- [x] 写周报\n"}`))
		case "/api/apps/_share":
			_, _ = w.Write([]byte(`{"url":"/share/tok"}`))
		case "/api/apps/_task/list":
			_, _ = w.Write([]byte(`{"tasks":[]}`))
		case "/api/apps/_task":
			_, _ = w.Write([]byte(`{"task":{"id":7}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer platform.Close()

	do := func(fn http.HandlerFunc, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set(headerPlatform, platform.URL)
		r.Header.Set(headerToken, "tok")
		r.Header.Set(headerProject, project)
		w := httptest.NewRecorder()
		fn(w, r)
		return w
	}

	if w := do(handleImport, `{"path":"TODO.md"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"imported":2`) {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	if w := do(handleSummary, `{}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "先做买牛奶") {
		t.Fatalf("summary: %d %s", w.Code, w.Body.String())
	}
	if w := do(handleShare, `{}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/share/tok") {
		t.Fatalf("share: %d %s", w.Code, w.Body.String())
	}
	if w := do(handleRemind, `{}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"taskId":7`) {
		t.Fatalf("remind: %d %s", w.Code, w.Body.String())
	}

	want := []string{"/api/apps/_read", "/api/apps/_ask", "/api/apps/_share", "/api/apps/_task/list", "/api/apps/_task"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("platform calls = %v, want %v", calls, want)
	}
}
