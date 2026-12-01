package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	app "github.com/clawbench-dev/clawbench/sdk/go"
)

// withWorkspace 给用例一个临时的私有目录，模拟平台注入的 APP_WORKSPACE。
func withWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	t.Setenv(app.EnvWorkspace, ws)
	return ws
}

// platformStub 起一个假的平台，记录应用后端发来的请求。
type platformStub struct {
	*httptest.Server
	method string
	path   string
	token  string
	proj   string
	body   map[string]any
	status int
	resp   string
}

func newPlatformStub(t *testing.T) *platformStub {
	t.Helper()
	s := &platformStub{status: http.StatusOK, resp: `{"ok":true}`}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.method = r.Method
		s.path = r.URL.Path
		s.token = r.Header.Get("X-ClawBench-App-Token")
		s.proj = r.Header.Get("X-ClawBench-Project")
		s.body = nil
		_ = json.NewDecoder(r.Body).Decode(&s.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(s.resp))
	}))
	t.Cleanup(s.Close)
	return s
}

// platformReq 构造一个带平台地址与令牌的请求，模拟平台转发注入的头。
func platformReq(t *testing.T, s *platformStub, method, target, body string) *http.Request {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, http.NoBody)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	r.Header.Set("X-ClawBench-Platform", s.URL)
	r.Header.Set("X-ClawBench-App-Token", "scoped-token-123456")
	r.Header.Set("X-ClawBench-Project", "/tmp/project")
	return r
}

func TestMaskToken(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"short", "***"},
		{"12345678", "***"},
		{"123456789", "12345678…"},
	}
	for _, c := range cases {
		if got := maskToken(c.in); got != c.want {
			t.Errorf("maskToken(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSafeJoin(t *testing.T) {
	ws := withWorkspace(t)

	got, err := safeJoin("note.txt")
	if err != nil {
		t.Fatalf("safeJoin: %v", err)
	}
	if got != filepath.Join(ws, "note.txt") {
		t.Fatalf("safeJoin = %q, want under %q", got, ws)
	}

	for _, bad := range []string{"", "a/b", `a\b`, ".", ".."} {
		if _, err := safeJoin(bad); err == nil {
			t.Errorf("safeJoin(%q) should fail", bad)
		}
	}
}

func TestWorkspaceRequiresEnv(t *testing.T) {
	t.Setenv(app.EnvWorkspace, "")
	if _, err := workspace(); err == nil {
		t.Fatal("workspace() should fail without APP_WORKSPACE")
	}
}

func TestHandleSelfEchoesInjectedHeaders(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/self", http.NoBody)
	r.Header.Set("X-ClawBench-App-ID", "demo-app")
	r.Header.Set("X-ClawBench-App-Token", "scoped-token-123456")
	r.Header.Set("X-ClawBench-Project", "/tmp/project")
	r.Header.Set("X-ClawBench-Platform", "http://127.0.0.1:1234")

	w := httptest.NewRecorder()
	handleSelf(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["calledAs"] != "demo-app" || body["projectPath"] != "/tmp/project" {
		t.Fatalf("identity not echoed: %+v", body)
	}
	if body["scopedToken"] != "scoped-token-123456"[:8]+"…" {
		t.Fatalf("token must be masked, got %v", body["scopedToken"])
	}
	if body["platform"] != "http://127.0.0.1:1234" {
		t.Fatalf("platform not echoed: %v", body["platform"])
	}
}

func TestHandleListMarksDirectories(t *testing.T) {
	ws := withWorkspace(t)
	if err := os.Mkdir(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	handleList(w, httptest.NewRequest(http.MethodGet, "/api/files/list", http.NoBody))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Workspace string   `json:"workspace"`
		Entries   []string `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	joined := strings.Join(body.Entries, ",")
	if !strings.Contains(joined, "sub/") || !strings.Contains(joined, "a.txt") {
		t.Fatalf("entries = %v", body.Entries)
	}
}

func TestHandleListWithoutWorkspaceFails(t *testing.T) {
	t.Setenv(app.EnvWorkspace, "")
	w := httptest.NewRecorder()
	handleList(w, httptest.NewRequest(http.MethodGet, "/api/files/list", http.NoBody))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", w.Code)
	}
}

func TestHandleWriteAndReadRoundTrip(t *testing.T) {
	withWorkspace(t)

	w := httptest.NewRecorder()
	handleWrite(w, httptest.NewRequest(http.MethodPost, "/api/files/write",
		strings.NewReader(`{"name":"note.txt","content":"hello"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("write status %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	handleRead(w, httptest.NewRequest(http.MethodGet, "/api/files/read?name=note.txt", http.NoBody))
	if w.Code != http.StatusOK {
		t.Fatalf("read status %d: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["content"] != "hello" {
		t.Fatalf("content = %v", body["content"])
	}
}

func TestHandleWriteRejectsBadRequests(t *testing.T) {
	withWorkspace(t)

	w := httptest.NewRecorder()
	handleWrite(w, httptest.NewRequest(http.MethodGet, "/api/files/write", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	handleWrite(w, httptest.NewRequest(http.MethodPost, "/api/files/write", strings.NewReader("not json")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	handleWrite(w, httptest.NewRequest(http.MethodPost, "/api/files/write",
		strings.NewReader(`{"name":"../escape","content":"x"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for escaping name", w.Code)
	}
}

func TestHandleReadMissingFile(t *testing.T) {
	withWorkspace(t)
	w := httptest.NewRecorder()
	handleRead(w, httptest.NewRequest(http.MethodGet, "/api/files/read?name=nope.txt", http.NoBody))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", w.Code)
	}
}

func TestHandleIndex(t *testing.T) {
	w := httptest.NewRecorder()
	handleIndex(w, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Demo Workbench") {
		t.Fatalf("index: status %d", w.Code)
	}

	w = httptest.NewRecorder()
	handleIndex(w, httptest.NewRequest(http.MethodGet, "/index.html", http.NoBody))
	if w.Code != http.StatusOK {
		t.Fatalf("index.html: status %d", w.Code)
	}

	w = httptest.NewRecorder()
	handleIndex(w, httptest.NewRequest(http.MethodGet, "/other", http.NoBody))
	if w.Code != http.StatusNotFound {
		t.Fatalf("other path: status %d, want 404", w.Code)
	}
}

// 平台地址由转发注入，SDK 不做默认值兜底：写死地址会在平台换端口时静默失效。
func TestFromRequestRequiresPlatformHeader(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	if _, err := app.FromRequest(r); err == nil {
		t.Fatal("missing platform header should fail")
	}
	r.Header.Set(app.HeaderPlatform, "http://example.test")
	if _, err := app.FromRequest(r); err == nil {
		t.Fatal("missing token should fail")
	}
	r.Header.Set(app.HeaderToken, "tok")
	if _, err := app.FromRequest(r); err != nil {
		t.Fatalf("FromRequest: %v", err)
	}
}

func TestHandleAskForwardsToPlatform(t *testing.T) {
	stub := newPlatformStub(t)
	stub.resp = `{"text":"hi"}`

	w := httptest.NewRecorder()
	handleAsk(w, platformReq(t, stub, http.MethodPost, "/api/ask", `{"prompt":"hello"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if stub.path != "/api/apps/_ask" || stub.method != http.MethodPost {
		t.Fatalf("forwarded to %s %s", stub.method, stub.path)
	}
	if stub.token != "scoped-token-123456" || stub.proj != "/tmp/project" {
		t.Fatalf("identity headers not forwarded: token=%q proj=%q", stub.token, stub.proj)
	}
	if stub.body["prompt"] != "hello" {
		t.Fatalf("body should carry the prompt, got %+v", stub.body)
	}
}

func TestHandleAskRejectsBadInput(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleAsk(w, platformReq(t, stub, http.MethodGet, "/api/ask", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	handleAsk(w, platformReq(t, stub, http.MethodPost, "/api/ask", "not json"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

func TestHandleNotifyForwardsToPlatform(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleNotify(w, platformReq(t, stub, http.MethodPost, "/api/notify", `{"title":"t","body":"b"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if stub.path != "/api/apps/_notify" {
		t.Fatalf("forwarded to %s", stub.path)
	}
}

func TestHandleShareForwardsToPlatform(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleShare(w, platformReq(t, stub, http.MethodPost, "/api/share", `{"path":"note.txt"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if stub.path != "/api/apps/_share" {
		t.Fatalf("forwarded to %s", stub.path)
	}
}

func TestHandleScriptForwardsToPlatform(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleScript(w, platformReq(t, stub, http.MethodPost, "/api/script", `{"script":"pwd"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if stub.path != "/api/apps/_script" {
		t.Fatalf("forwarded to %s", stub.path)
	}
}

func TestHandleTaskForwardsToPlatform(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleTask(w, platformReq(t, stub, http.MethodPost, "/api/task",
		`{"name":"n","cron":"0 * * * *","script":"true"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if stub.path != "/api/apps/_task" {
		t.Fatalf("forwarded to %s", stub.path)
	}
}

func TestHandleTaskListForwardsToPlatform(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleTaskList(w, platformReq(t, stub, http.MethodPost, "/api/task/list", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if stub.path != "/api/apps/_task/list" {
		t.Fatalf("forwarded to %s", stub.path)
	}
}

func TestHandleTaskListRejectsNonPost(t *testing.T) {
	stub := newPlatformStub(t)
	w := httptest.NewRecorder()
	handleTaskList(w, platformReq(t, stub, http.MethodGet, "/api/task/list", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
}

func TestCallPlatformPropagatesPlatformStatus(t *testing.T) {
	stub := newPlatformStub(t)
	stub.status = http.StatusInternalServerError
	stub.resp = `{"error":"boom"}`

	w := httptest.NewRecorder()
	handleAsk(w, platformReq(t, stub, http.MethodPost, "/api/ask", `{"prompt":"x"}`))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want the platform's 500", w.Code)
	}
}

func TestCallPlatformUnreachableIsBadGateway(t *testing.T) {
	stub := newPlatformStub(t)
	req := platformReq(t, stub, http.MethodPost, "/api/ask", `{"prompt":"x"}`)
	stub.Close()

	w := httptest.NewRecorder()
	handleAsk(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", w.Code)
	}
}

func TestHandleNotifyRejectsBadInput(t *testing.T) {
	stub := newPlatformStub(t)

	w := httptest.NewRecorder()
	handleNotify(w, platformReq(t, stub, http.MethodGet, "/api/notify", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	handleNotify(w, platformReq(t, stub, http.MethodPost, "/api/notify", "not json"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	req := platformReq(t, stub, http.MethodPost, "/api/notify", `{"title":"t"}`)
	stub.Close()
	w = httptest.NewRecorder()
	handleNotify(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", w.Code)
	}
}

func TestHandleShareRejectsBadInput(t *testing.T) {
	stub := newPlatformStub(t)
	w := httptest.NewRecorder()
	handleShare(w, platformReq(t, stub, http.MethodGet, "/api/share", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
	w = httptest.NewRecorder()
	handleShare(w, platformReq(t, stub, http.MethodPost, "/api/share", "not json"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

func TestHandleScriptRejectsBadInput(t *testing.T) {
	stub := newPlatformStub(t)
	w := httptest.NewRecorder()
	handleScript(w, platformReq(t, stub, http.MethodGet, "/api/script", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
	w = httptest.NewRecorder()
	handleScript(w, platformReq(t, stub, http.MethodPost, "/api/script", "not json"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

func TestHandleTaskRejectsBadInput(t *testing.T) {
	stub := newPlatformStub(t)
	w := httptest.NewRecorder()
	handleTask(w, platformReq(t, stub, http.MethodGet, "/api/task", ""))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
	w = httptest.NewRecorder()
	handleTask(w, platformReq(t, stub, http.MethodPost, "/api/task", "not json"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

func TestHandleReadRejectsEscapingName(t *testing.T) {
	withWorkspace(t)
	w := httptest.NewRecorder()
	handleRead(w, httptest.NewRequest(http.MethodGet, "/api/files/read?name=../x", http.NoBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

func TestWorkspacePathThatIsAFileFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(app.EnvWorkspace, path)

	w := httptest.NewRecorder()
	handleList(w, httptest.NewRequest(http.MethodGet, "/api/files/list", http.NoBody))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", w.Code)
	}
}

// 平台地址非法时，SDK 在发请求前就失败，处理器按 502 返回。
func TestBadPlatformURLIsBadGateway(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/ask", strings.NewReader(`{"prompt":"x"}`))
	r.Header.Set(app.HeaderPlatform, "://bad-url")
	r.Header.Set(app.HeaderToken, "tok")

	w := httptest.NewRecorder()
	handleAsk(w, r)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", w.Code)
	}
}
