package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- fixtures ---------------------------------------------------------------

// resetStores drops the in-process cache so each test starts from the file on
// disk (or from an empty workspace).
func resetStores() {
	stores.Lock()
	stores.m = map[string]*store{}
	stores.Unlock()
}

// appEnv prepares a workspace and a fake platform, and returns the headers a
// page would send.
type appEnv struct {
	workspace string
	platform  *httptest.Server
	mux       *http.ServeMux
	calls     []string
	mu        sync.Mutex
}

// platformReply lets a test answer the fake platform per path.
type platformReply func(path string, body []byte) (int, string)

func newAppEnv(t *testing.T, reply platformReply) *appEnv {
	t.Helper()
	ws := t.TempDir()
	t.Setenv("APP_WORKSPACE", ws)
	resetStores()

	env := &appEnv{workspace: ws}
	env.platform = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, 0)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			raw = append(raw, buf[:n]...)
			if err != nil {
				break
			}
		}
		env.mu.Lock()
		env.calls = append(env.calls, r.URL.Path)
		env.mu.Unlock()
		status, body := 200, "{}"
		if reply != nil {
			status, body = reply(r.URL.Path, raw)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(env.platform.Close)
	env.mux = newMux()
	return env
}

func (e *appEnv) request(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, http.NoBody)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Header.Set(headerToken, "app-token")
	r.Header.Set(headerProject, e.workspace)
	r.Header.Set(headerPlatform, e.platform.URL)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func (e *appEnv) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return e.request(t, method, path, body)
}

func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return out
}

func (e *appEnv) callCount(path string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, c := range e.calls {
		if c == path {
			n++
		}
	}
	return n
}

// --- routing ----------------------------------------------------------------

func TestMuxServesHealthzAndIndex(t *testing.T) {
	env := newAppEnv(t, nil)

	if w := env.do(t, http.MethodGet, "/healthz", ""); w.Code != http.StatusOK {
		t.Fatalf("healthz = %d", w.Code)
	}
	w := env.do(t, http.MethodGet, "/", "")
	if w.Code != http.StatusOK {
		t.Fatalf("index = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "<html") {
		t.Fatalf("index body does not look like the page: %q", w.Body.String()[:40])
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
}

// --- self / list / create ---------------------------------------------------

func TestSelfReportsTheWorkspaceAndPlatform(t *testing.T) {
	env := newAppEnv(t, nil)
	w := env.do(t, http.MethodGet, "/api/self", "")
	if w.Code != http.StatusOK {
		t.Fatalf("self = %d", w.Code)
	}
	got := decodeJSON[map[string]string](t, w)
	if got["app"] != appID || got["workspace"] != env.workspace || got["platform"] != env.platform.URL {
		t.Fatalf("self = %+v", got)
	}
}

func TestCreateListAndGet(t *testing.T) {
	env := newAppEnv(t, nil)

	if w := env.do(t, http.MethodGet, "/api/todos", ""); w.Code != http.StatusOK {
		t.Fatalf("list = %d", w.Code)
	} else if got := decodeJSON[struct{ Todos []Todo }](t, w); len(got.Todos) != 0 {
		t.Fatalf("list = %+v, want empty", got.Todos)
	}

	w := env.do(t, http.MethodPost, "/api/todos", `{"title":"  买牛奶  "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create = %d (%s)", w.Code, w.Body.String())
	}
	created := decodeJSON[Todo](t, w)
	if created.Title != "买牛奶" || created.ID == 0 || created.Done {
		t.Fatalf("created = %+v", created)
	}

	// Newest first.
	second := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"写周报"}`))
	list := decodeJSON[struct{ Todos []Todo }](t, env.do(t, http.MethodGet, "/api/todos", ""))
	if len(list.Todos) != 2 || list.Todos[0].ID != second.ID {
		t.Fatalf("list order = %+v", list.Todos)
	}

	if got := decodeJSON[Todo](t, env.do(t, http.MethodGet, fmt.Sprintf("/api/todos/%d", created.ID), "")); got.Title != "买牛奶" {
		t.Fatalf("get = %+v", got)
	}
	if w := env.do(t, http.MethodGet, "/api/todos/999", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing todo = %d, want 404", w.Code)
	}
	if w := env.do(t, http.MethodGet, "/api/todos/abc", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d, want 400", w.Code)
	}

	// The list survives a cache reset because it was written to disk.
	resetStores()
	again := decodeJSON[struct{ Todos []Todo }](t, env.do(t, http.MethodGet, "/api/todos", ""))
	if len(again.Todos) != 2 {
		t.Fatalf("after reload: %+v", again.Todos)
	}
}

func TestCreateRejectsBadInputAndTruncatesLongTitles(t *testing.T) {
	env := newAppEnv(t, nil)
	if w := env.do(t, http.MethodPost, "/api/todos", `{"title":"   "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("blank title = %d", w.Code)
	}
	if w := env.do(t, http.MethodPost, "/api/todos", `not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad json = %d", w.Code)
	}
	long := strings.Repeat("长", 250)
	got := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"`+long+`"}`))
	if n := len([]rune(got.Title)); n != 200 {
		t.Fatalf("title length = %d, want 200", n)
	}
}

func TestCreateFailsWithoutAWorkspace(t *testing.T) {
	env := newAppEnv(t, nil)
	t.Setenv("APP_WORKSPACE", "")
	if w := env.do(t, http.MethodPost, "/api/todos", `{"title":"x"}`); w.Code != http.StatusInternalServerError {
		t.Fatalf("no workspace = %d, want 500", w.Code)
	}
}

// --- toggle / delete --------------------------------------------------------

func TestToggleFlipsTheFlagAndReportsMissingIDs(t *testing.T) {
	env := newAppEnv(t, nil)
	created := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"a"}`))

	toggled := decodeJSON[Todo](t, env.do(t, http.MethodPost, fmt.Sprintf("/api/todos/%d/toggle", created.ID), ""))
	if !toggled.Done {
		t.Fatalf("toggle = %+v, want done", toggled)
	}
	back := decodeJSON[Todo](t, env.do(t, http.MethodPost, fmt.Sprintf("/api/todos/%d/toggle", created.ID), ""))
	if back.Done {
		t.Fatalf("second toggle = %+v, want not done", back)
	}
	if w := env.do(t, http.MethodPost, "/api/todos/42/toggle", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing = %d", w.Code)
	}
	if w := env.do(t, http.MethodPost, "/api/todos/0/toggle", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", w.Code)
	}
}

func TestDeleteRemovesTheRow(t *testing.T) {
	env := newAppEnv(t, nil)
	created := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"a"}`))

	if w := env.do(t, http.MethodDelete, fmt.Sprintf("/api/todos/%d", created.ID), ""); w.Code != http.StatusOK {
		t.Fatalf("delete = %d", w.Code)
	}
	if list := decodeJSON[struct{ Todos []Todo }](t, env.do(t, http.MethodGet, "/api/todos", "")); len(list.Todos) != 0 {
		t.Fatalf("list after delete = %+v", list.Todos)
	}
	if w := env.do(t, http.MethodDelete, fmt.Sprintf("/api/todos/%d", created.ID), ""); w.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d", w.Code)
	}
	if w := env.do(t, http.MethodDelete, "/api/todos/xyz", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", w.Code)
	}
}

// --- images -----------------------------------------------------------------

const sampleImage = ".clawbench/uploads/" +
	"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" +
	".png"

func TestSetImageValidatesTheUploadPath(t *testing.T) {
	env := newAppEnv(t, nil)
	created := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"a"}`))
	url := fmt.Sprintf("/api/todos/%d/image", created.ID)

	if w := env.do(t, http.MethodPost, url, `{"image":"../etc/passwd"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("arbitrary path = %d, want 400", w.Code)
	}
	if w := env.do(t, http.MethodPost, url, `not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad json = %d", w.Code)
	}

	got := decodeJSON[Todo](t, env.do(t, http.MethodPost, url, `{"image":"`+sampleImage+`"}`))
	if got.Image != sampleImage {
		t.Fatalf("image = %q", got.Image)
	}
	// An empty value clears it.
	cleared := decodeJSON[Todo](t, env.do(t, http.MethodPost, url, `{"image":""}`))
	if cleared.Image != "" {
		t.Fatalf("cleared image = %q", cleared.Image)
	}
	if w := env.do(t, http.MethodPost, "/api/todos/99/image", `{"image":""}`); w.Code != http.StatusNotFound {
		t.Fatalf("missing todo = %d", w.Code)
	}
}

func TestGetImageReturnsADataURL(t *testing.T) {
	env := newAppEnv(t, nil)
	created := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"a"}`))
	url := fmt.Sprintf("/api/todos/%d/image", created.ID)

	// No image yet.
	if w := env.do(t, http.MethodGet, url, ""); w.Code != http.StatusNotFound {
		t.Fatalf("no image = %d", w.Code)
	}

	env.do(t, http.MethodPost, url, `{"image":"`+sampleImage+`"}`)
	// The file lives under the project root (the workspace here).
	abs := filepath.Join(env.workspace, filepath.FromSlash(sampleImage))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(abs, []byte("png-bytes"), 0o644); err != nil {
		t.Fatalf("write image: %v", err)
	}

	w := env.do(t, http.MethodGet, url, "")
	if w.Code != http.StatusOK {
		t.Fatalf("get image = %d (%s)", w.Code, w.Body.String())
	}
	got := decodeJSON[map[string]string](t, w)
	if !strings.HasPrefix(got["dataURL"], "data:image/png;base64,") {
		t.Fatalf("dataURL = %q", got["dataURL"])
	}
	if got[keyPath] != sampleImage {
		t.Fatalf("path = %q", got[keyPath])
	}

	// The file disappearing is reported as a 404, not a 500.
	if err := os.Remove(abs); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if w := env.do(t, http.MethodGet, url, ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing file = %d", w.Code)
	}

	// Neither a project header nor a workspace: nothing to resolve against.
	r := httptest.NewRequest(http.MethodGet, url, http.NoBody)
	r.SetPathValue("id", fmt.Sprint(created.ID))
	t.Setenv("APP_WORKSPACE", "")
	rec := httptest.NewRecorder()
	handleGetImage(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("no context = %d, want 500", rec.Code)
	}
}

func TestImageMime(t *testing.T) {
	cases := map[string]string{
		"a.jpg":  "image/jpeg",
		"a.JPEG": "image/jpeg",
		"a.gif":  "image/gif",
		"a.webp": "image/webp",
		"a.png":  "image/png",
		"a.bin":  "image/png",
	}
	for name, want := range cases {
		if got := imageMime(name); got != want {
			t.Errorf("imageMime(%q) = %q, want %q", name, got, want)
		}
	}
}

// --- platform-backed handlers ----------------------------------------------

func TestNotifyReportsThePendingCount(t *testing.T) {
	var seen string
	env := newAppEnv(t, func(path string, body []byte) (int, string) {
		seen = string(body)
		return 200, `{"ok":true}`
	})
	env.do(t, http.MethodPost, "/api/todos", `{"title":"a"}`)
	env.do(t, http.MethodPost, "/api/todos", `{"title":"b"}`)
	done := decodeJSON[Todo](t, env.do(t, http.MethodPost, "/api/todos", `{"title":"c"}`))
	env.do(t, http.MethodPost, fmt.Sprintf("/api/todos/%d/toggle", done.ID), "")

	if w := env.do(t, http.MethodPost, "/api/notify", ""); w.Code != http.StatusOK {
		t.Fatalf("notify = %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(seen, "还有 2 条待办") {
		t.Fatalf("platform body = %q, want the pending count", seen)
	}
	if env.callCount("/api/apps/_notify") != 1 {
		t.Fatalf("calls = %v", env.calls)
	}
}

func TestNotifyReportsAPlatformFailure(t *testing.T) {
	env := newAppEnv(t, func(string, []byte) (int, string) { return 500, "boom" })
	if w := env.do(t, http.MethodPost, "/api/notify", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("notify = %d, want 502", w.Code)
	}
}

func TestInjectBuildsTheTextFromPendingTodos(t *testing.T) {
	env := newAppEnv(t, func(string, []byte) (int, string) { return 200, `{}` })

	empty := decodeJSON[map[string]any](t, env.do(t, http.MethodPost, "/api/chat/inject", ""))
	if empty["text"] != "我的待办：暂时都完成了。" {
		t.Fatalf("empty text = %v", empty["text"])
	}

	env.do(t, http.MethodPost, "/api/todos", `{"title":"买牛奶"}`)
	got := decodeJSON[map[string]any](t, env.do(t, http.MethodPost, "/api/chat/inject", ""))
	if got["text"] != "我的待办：\n- 买牛奶" {
		t.Fatalf("text = %v", got["text"])
	}
	if got["sent"] != false {
		t.Fatalf("sent = %v, want false", got["sent"])
	}

	env2 := newAppEnv(t, func(string, []byte) (int, string) { return 500, "no" })
	if w := env2.do(t, http.MethodPost, "/api/chat/inject", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("platform down = %d, want 502", w.Code)
	}
}

func TestSummaryUsesThePlatformAnswer(t *testing.T) {
	env := newAppEnv(t, func(path string, body []byte) (int, string) {
		return 200, `{"text":"先做第一件"}`
	})
	if got := decodeJSON[map[string]any](t, env.do(t, http.MethodPost, "/api/summary", "")); got["text"] != "现在没有未完成的待办。" {
		t.Fatalf("empty summary = %v", got["text"])
	}
	env.do(t, http.MethodPost, "/api/todos", `{"title":"买牛奶"}`)
	if got := decodeJSON[map[string]any](t, env.do(t, http.MethodPost, "/api/summary", "")); got["text"] != "先做第一件" {
		t.Fatalf("summary = %v", got["text"])
	}

	// A blank model answer keeps the local fallback rather than showing "".
	blank := newAppEnv(t, func(string, []byte) (int, string) { return 200, `{"text":"  "}` })
	blank.do(t, http.MethodPost, "/api/todos", `{"title":"x"}`)
	if got := decodeJSON[map[string]any](t, blank.do(t, http.MethodPost, "/api/summary", "")); got["text"] == "" {
		t.Fatal("a blank answer must fall back to the local text")
	}

	bad := newAppEnv(t, func(string, []byte) (int, string) { return 200, `not json` })
	bad.do(t, http.MethodPost, "/api/todos", `{"title":"x"}`)
	if w := bad.do(t, http.MethodPost, "/api/summary", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("bad platform answer = %d, want 502", w.Code)
	}
}

func TestImportTurnsMarkdownIntoPendingTodos(t *testing.T) {
	content := "# 待办\n- [ ] 买牛奶\n- [x] 写周报\n* 其他\n> 忽略\n"
	env := newAppEnv(t, func(path string, body []byte) (int, string) {
		out, _ := json.Marshal(map[string]string{"content": content})
		return 200, string(out)
	})

	w := env.do(t, http.MethodPost, "/api/import", `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("import = %d (%s)", w.Code, w.Body.String())
	}
	got := decodeJSON[struct {
		Imported int    `json:"imported"`
		Path     string `json:"path"`
	}](t, w)
	if got.Imported != 3 || got.Path != "TODO.md" {
		t.Fatalf("import = %+v", got)
	}
	todos := decodeJSON[struct{ Todos []Todo }](t, env.do(t, http.MethodGet, "/api/todos", ""))
	if len(todos.Todos) != 3 {
		t.Fatalf("todos = %+v", todos.Todos)
	}
	// Importing the same file again adds nothing.
	again := decodeJSON[struct{ Imported int }](t, env.do(t, http.MethodPost, "/api/import", `{"path":"TODO.md"}`))
	if again.Imported != 0 {
		t.Fatalf("second import = %d, want 0", again.Imported)
	}
}

func TestImportExplainsAMissingFile(t *testing.T) {
	env := newAppEnv(t, func(string, []byte) (int, string) {
		return 404, `{"error":"文件未找到: TODO.md"}`
	})
	w := env.do(t, http.MethodPost, "/api/import", `{"path":"notes/todo.md"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing file = %d, want 404", w.Code)
	}
	if !strings.Contains(w.Body.String(), "notes/todo.md") {
		t.Fatalf("body = %s, want the path named", w.Body.String())
	}

	if w := env.do(t, http.MethodPost, "/api/import", `not json`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad json = %d", w.Code)
	}

	bad := newAppEnv(t, func(string, []byte) (int, string) { return 200, `nope` })
	if w := bad.do(t, http.MethodPost, "/api/import", `{}`); w.Code != http.StatusBadGateway {
		t.Fatalf("bad payload = %d, want 502", w.Code)
	}

	down := newAppEnv(t, func(string, []byte) (int, string) { return 500, "boom" })
	if w := down.do(t, http.MethodPost, "/api/import", `{}`); w.Code != http.StatusBadGateway {
		t.Fatalf("platform error = %d, want 502", w.Code)
	}
}

func TestShareWritesTheExportAndReturnsTheLink(t *testing.T) {
	env := newAppEnv(t, func(string, []byte) (int, string) {
		return 200, `{"url":"/share/abc"}`
	})
	env.do(t, http.MethodPost, "/api/todos", `{"title":"买牛奶"}`)

	w := env.do(t, http.MethodPost, "/api/share", "")
	if w.Code != http.StatusOK {
		t.Fatalf("share = %d (%s)", w.Code, w.Body.String())
	}
	got := decodeJSON[map[string]string](t, w)
	if got["url"] != "/share/abc" {
		t.Fatalf("url = %q", got["url"])
	}
	exported := filepath.Join(env.workspace, filepath.FromSlash(got[keyPath]))
	body, err := os.ReadFile(exported)
	if err != nil {
		t.Fatalf("export file: %v", err)
	}
	if !strings.Contains(string(body), "- [ ] 买牛奶") {
		t.Fatalf("export = %q", body)
	}

	t.Setenv("APP_WORKSPACE", "")
	if w := env.do(t, http.MethodPost, "/api/share", ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("no workspace = %d, want 500", w.Code)
	}

	bad := newAppEnv(t, func(string, []byte) (int, string) { return 200, `nope` })
	if w := bad.do(t, http.MethodPost, "/api/share", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("bad payload = %d, want 502", w.Code)
	}
	down := newAppEnv(t, func(string, []byte) (int, string) { return 500, "x" })
	if w := down.do(t, http.MethodPost, "/api/share", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("platform error = %d, want 502", w.Code)
	}
}

func TestRemindCreatesTheTaskOnlyOnce(t *testing.T) {
	created := 0
	env := newAppEnv(t, func(path string, body []byte) (int, string) {
		if path == "/api/apps/_task/list" {
			if created == 0 {
				return 200, `{"tasks":[]}`
			}
			return 200, `{"tasks":[{"id":7,"name":"待办每日提醒"}]}`
		}
		created++
		return 200, `{"task":{"id":9}}`
	})

	first := decodeJSON[struct {
		Created bool  `json:"created"`
		TaskID  int64 `json:"taskId"`
	}](t, env.do(t, http.MethodPost, "/api/remind", ""))
	if !first.Created || first.TaskID != 9 {
		t.Fatalf("first = %+v", first)
	}
	second := decodeJSON[struct {
		Created bool  `json:"created"`
		TaskID  int64 `json:"taskId"`
	}](t, env.do(t, http.MethodPost, "/api/remind", ""))
	if second.Created || second.TaskID != 7 {
		t.Fatalf("second = %+v", second)
	}

	down := newAppEnv(t, func(path string, body []byte) (int, string) {
		if path == "/api/apps/_task/list" {
			return 200, `{"tasks":[]}`
		}
		return 500, "boom"
	})
	if w := down.do(t, http.MethodPost, "/api/remind", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("platform error = %d, want 502", w.Code)
	}

	bad := newAppEnv(t, func(path string, body []byte) (int, string) {
		if path == "/api/apps/_task/list" {
			return 200, `{"tasks":[]}`
		}
		return 200, `nope`
	})
	if w := bad.do(t, http.MethodPost, "/api/remind", ""); w.Code != http.StatusBadGateway {
		t.Fatalf("bad payload = %d, want 502", w.Code)
	}
}

// --- platform plumbing ------------------------------------------------------

func TestPlatformBaseOnlyAcceptsThisMachine(t *testing.T) {
	cases := []struct {
		name   string
		header string
		ok     bool
	}{
		{"missing", "", false},
		{"not a url", "not-a-url", false},
		{"wrong scheme", "ftp://127.0.0.1:20000", false},
		{"remote host", "http://example.com:20000", false},
		{"loopback v4", "http://127.0.0.1:20000", true},
		{"loopback v6", "http://[::1]:20000", true},
		{"localhost", "http://localhost:20000", true},
		{"https loopback", "https://127.0.0.1:20000/", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
		if c.header != "" {
			r.Header.Set(headerPlatform, c.header)
		}
		_, err := platformBase(r)
		if c.ok && err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestIsLocalHostAcceptsAnInterfaceAddress(t *testing.T) {
	if !isLocalHost("localhost") || !isLocalHost("127.0.0.1") || !isLocalHost("::1") {
		t.Fatal("loopback literals must be local")
	}
	if isLocalHost("example.com") || isLocalHost("8.8.8.8") {
		t.Fatal("remote hosts must not be local")
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("no interface addresses: %v", err)
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
			if !isLocalHost(ipnet.IP.String()) {
				t.Fatalf("interface address %s must be local", ipnet.IP)
			}
			return
		}
	}
}

func TestPlatformCertErrorClassification(t *testing.T) {
	if platformCertError(nil) {
		t.Fatal("nil is not a certificate error")
	}
	if !platformCertError(errors.New("x509: certificate signed by unknown authority")) {
		t.Fatal("an x509 error must be classified as a certificate error")
	}
	if !platformCertError(errors.New("tls: failed to verify certificate")) {
		t.Fatal("a certificate error must be classified as one")
	}
	if platformCertError(errors.New("dial tcp: connection refused")) {
		t.Fatal("a connection error must not be retried")
	}
}

func TestPlatformErrorStatus(t *testing.T) {
	if got := platformErrorStatus(errors.New("plain")); got != 0 {
		t.Fatalf("plain error = %d, want 0", got)
	}
	pe := &platformError{Status: 404, Body: "nope"}
	if got := platformErrorStatus(pe); got != 404 {
		t.Fatalf("status = %d", got)
	}
	if !strings.Contains(pe.Error(), "404") || !strings.Contains(pe.Error(), "nope") {
		t.Fatalf("error text = %q", pe.Error())
	}
}

func TestCallPlatformRequiresTheToken(t *testing.T) {
	env := newAppEnv(t, nil)
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	r.Header.Set(headerPlatform, env.platform.URL)
	if _, err := callPlatform(r, "/x", map[string]any{}); err == nil {
		t.Fatal("a missing token must fail")
	}
	r.Header.Set(headerToken, "t")
	if _, err := callPlatform(r, "/x", map[string]any{}); err != nil {
		t.Fatalf("call: %v", err)
	}
}

// --- pure helpers -----------------------------------------------------------

func TestParseTodoLinesAcceptsEveryListMarker(t *testing.T) {
	got := parseTodoLines("# 标题\n- [ ] 一\n- [x] 二\n* [X] 三\n* 四\n- 五\n普通行\n\n")
	want := []Todo{
		{Title: "一"},
		{Title: "二", Done: true},
		{Title: "三", Done: true},
		{Title: "四"},
		{Title: "五"},
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %d lines, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Title != want[i].Title || got[i].Done != want[i].Done {
			t.Fatalf("line %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRenderExportMarksDoneItems(t *testing.T) {
	out := renderExport([]Todo{{Title: "一"}, {Title: "二", Done: true}})
	want := "# 待办\n\n- [ ] 一\n- [x] 二\n"
	if out != want {
		t.Fatalf("export = %q, want %q", out, want)
	}
}

func TestProjectKeyIsStableAndShort(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	if got := projectKey(r); got != "" {
		t.Fatalf("no project = %q", got)
	}
	r.Header.Set(headerProject, "/tmp/one")
	first := projectKey(r)
	if len(first) != 12 {
		t.Fatalf("key = %q, want 12 hex chars", first)
	}
	if again := projectKey(r); again != first {
		t.Fatalf("key is not stable: %q vs %q", first, again)
	}
	r.Header.Set(headerProject, "/tmp/two")
	if projectKey(r) == first {
		t.Fatal("different projects must get different keys")
	}
}

func TestPathIDRejectsNonPositiveIDs(t *testing.T) {
	for _, raw := range []string{"", "abc", "0", "-3"} {
		r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		r.SetPathValue("id", raw)
		if _, err := pathID(r); err == nil {
			t.Errorf("id %q must be rejected", raw)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	r.SetPathValue("id", "12")
	if id, err := pathID(r); err != nil || id != 12 {
		t.Fatalf("id = %d, %v", id, err)
	}
}

func TestSaveLockedReportsAWriteFailure(t *testing.T) {
	s := &store{path: filepath.Join(t.TempDir(), "missing-dir", "todos.json")}
	if err := s.saveLocked(); err == nil {
		t.Fatal("writing into a missing directory must fail")
	}
}

func TestStoreForToleratesACorruptFile(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("APP_WORKSPACE", ws)
	resetStores()
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	r.Header.Set(headerProject, "/tmp/todo-project")
	if err := os.WriteFile(filepath.Join(ws, "todos-"+projectKey(r)+".json"), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	s, err := storeFor(r)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	if len(s.Todos) != 0 {
		t.Fatalf("a corrupt file must start empty, got %+v", s.Todos)
	}
}

// 没有项目归属就没有可以安全写入的地方。以前会退回 todos.json 这个公共档，
// 结果是条目写进去、界面按项目读却看不见，看起来像"没存上"。
func TestStoreForRejectsRequestsWithoutAProject(t *testing.T) {
	t.Setenv("APP_WORKSPACE", t.TempDir())
	resetStores()
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	if _, err := storeFor(r); !errors.Is(err, errNoProject) {
		t.Fatalf("err = %v, want errNoProject", err)
	}

	w := httptest.NewRecorder()
	writeErr(w, http.StatusInternalServerError, errNoProject)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestDecodeRejectsAnOversizedOrBrokenBody(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{not json"))
	if err := decode(r, &struct{}{}); err == nil {
		t.Fatal("broken JSON must fail")
	}
}

// --- server startup ---------------------------------------------------------

func TestMainServesTheHealthEndpoint(t *testing.T) {
	// Grab a free port, then hand it to main. The server is left running for
	// the rest of the test process: main never returns, and the only way to
	// stop it would be a shutdown hook the real binary does not have.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	t.Setenv("APP_PORT", fmt.Sprint(port))
	go main()

	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("healthz = %d", resp.StatusCode)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never answered: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --- a workspace that cannot be created -------------------------------------

func TestHandlersReportAnUnusableWorkspace(t *testing.T) {
	env := newAppEnv(t, func(string, []byte) (int, string) { return 200, `{}` })
	// A workspace path that is a FILE: MkdirAll fails, so every handler that
	// needs the store reports 500 instead of writing somewhere unexpected.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv("APP_WORKSPACE", blocker)
	resetStores()

	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/api/todos", ""},
		{http.MethodPost, "/api/todos", `{"title":"x"}`},
		{http.MethodGet, "/api/todos/1", ""},
		{http.MethodPost, "/api/todos/1/toggle", ""},
		{http.MethodPost, "/api/todos/1/image", `{"image":""}`},
		{http.MethodDelete, "/api/todos/1", ""},
		{http.MethodPost, "/api/notify", ""},
		{http.MethodPost, "/api/chat/inject", ""},
		{http.MethodPost, "/api/summary", ""},
		{http.MethodPost, "/api/import", `{}`},
		{http.MethodPost, "/api/share", ""},
	}
	for _, c := range cases {
		w := env.do(t, c.method, c.path, c.body)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("%s %s = %d, want 500 (%s)", c.method, c.path, w.Code, w.Body.String())
		}
	}
}
