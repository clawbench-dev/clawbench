package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeBackend 模拟平台的应用代理 + 待办后端。
type fakeBackend struct {
	started  atomic.Int32
	conflict atomic.Bool
	requests atomic.Int32
}

func (f *fakeBackend) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/apps/todo-app/start", func(w http.ResponseWriter, r *http.Request) {
		f.started.Add(1)
		f.conflict.Store(false)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/apps/todo-app/api/todos", func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		if f.conflict.Load() {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"app is not running"}`))
			return
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"todos":[{"id":1,"title":"买牛奶","done":false}]}`))
		case http.MethodPost:
			var in struct {
				Title string `json:"title"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 2, "title": in.Title, "done": false})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/apps/todo-app/api/todos/2/toggle", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":2,"title":"写周报","done":true}`))
	})
	mux.HandleFunc("/api/apps/todo-app/api/todos/2", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":2,"title":"写周报","done":false}`))
	})
	return mux
}

func newTestServer(t *testing.T, cardPrompt string) (*server, *fakeBackend) {
	t.Helper()
	backend := &fakeBackend{}
	srv := httptest.NewServer(backend.handler())
	t.Cleanup(srv.Close)
	return &server{
		api: &apiClient{
			baseURL:    srv.URL,
			token:      "tok",
			project:    "/proj",
			cookieName: "clawbench_project",
			client:     srv.Client(),
		},
		cardPrompt: cardPrompt,
	}, backend
}

func call(t *testing.T, s *server, name string, args string) rpcResponse {
	t.Helper()
	params := `{"name":"` + name + `","arguments":` + args + `}`
	return s.callTool(json.RawMessage(`1`), json.RawMessage(params))
}

func resultText(t *testing.T, resp rpcResponse) string {
	t.Helper()
	m, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("result is not an object: %#v", resp.Result)
	}
	content, ok := m["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("content = %#v", m["content"])
	}
	item := content[0].(map[string]any)
	text, _ := item["text"].(string)
	return text
}

func isErrorResult(resp rpcResponse) bool {
	m, _ := resp.Result.(map[string]any)
	v, _ := m["isError"].(bool)
	return v
}

func TestToolsListHasFiveTools(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := s.handle(rpcRequest{ID: json.RawMessage(`1`), Method: "tools/list"})
	m := resp.Result.(map[string]any)
	tools := m["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("got %d tools, want 5", len(tools))
	}
	names := map[string]bool{}
	for _, raw := range tools {
		names[raw.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"list_todos", "create_todo", "get_todo", "toggle_todo", "delete_todo"} {
		if !names[want] {
			t.Fatalf("missing tool %s", want)
		}
	}
}

func TestInitializeEchoesProtocolVersion(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := s.handle(rpcRequest{
		ID:     json.RawMessage(`1`),
		Method: "initialize",
		Params: json.RawMessage(`{"protocolVersion":"2025-06-18"}`),
	})
	m := resp.Result.(map[string]any)
	if m["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion = %v", m["protocolVersion"])
	}
}

func TestListTodos(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := call(t, s, "list_todos", `{}`)
	if isErrorResult(resp) {
		t.Fatalf("unexpected error: %s", resultText(t, resp))
	}
	text := resultText(t, resp)
	if !strings.Contains(text, "买牛奶") || !strings.Contains(text, `"id":1`) {
		t.Fatalf("unexpected result: %s", text)
	}
}

// card_prompt 是一段 cb-card 围栏块（平台认这个形状），数字由工具算好，
// 不让模型自己数。JSON 用 json.Marshal 拼，所以引号与转义总是合法的。
func TestListTodosCardPromptIsCardBlock(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := call(t, s, "list_todos", `{}`)
	if isErrorResult(resp) {
		t.Fatalf("unexpected error: %s", resultText(t, resp))
	}
	var out struct {
		CardPrompt string `json:"card_prompt"`
	}
	if err := json.Unmarshal([]byte(resultText(t, resp)), &out); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	want := "```cb-card\n{\"card\":\"todo-stats\",\"data\":{\"done\":0,\"total\":1}}\n```"
	if !strings.Contains(out.CardPrompt, want) {
		t.Fatalf("card_prompt = %q, want it to contain %q", out.CardPrompt, want)
	}
	if strings.Contains(out.CardPrompt, "<todo-stats") {
		t.Fatalf("card_prompt still teaches the old tag: %q", out.CardPrompt)
	}
}

func TestCreateTodoIncludesCardPrompt(t *testing.T) {
	s, _ := newTestServer(t, "CARD-HINT")
	resp := call(t, s, "create_todo", `{"title":"写周报"}`)
	if isErrorResult(resp) {
		t.Fatalf("unexpected error: %s", resultText(t, resp))
	}
	text := resultText(t, resp)
	if !strings.Contains(text, "写周报") || !strings.Contains(text, "CARD-HINT") {
		t.Fatalf("card prompt missing: %s", text)
	}
}

func TestCreateTodoRejectsEmptyTitle(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := call(t, s, "create_todo", `{"title":"  "}`)
	if !isErrorResult(resp) {
		t.Fatal("empty title must be an error")
	}
}

func TestToggleAndDelete(t *testing.T) {
	s, backend := newTestServer(t, "")
	resp := call(t, s, "toggle_todo", `{"id":2}`)
	if isErrorResult(resp) || !strings.Contains(resultText(t, resp), `"done":true`) {
		t.Fatalf("toggle failed: %s", resultText(t, resp))
	}
	resp = call(t, s, "delete_todo", `{"id":2}`)
	if isErrorResult(resp) || !strings.Contains(resultText(t, resp), `"ok":true`) {
		t.Fatalf("delete failed: %s", resultText(t, resp))
	}
	// 删除前先确保应用在跑，避免「先确认、再因 409 重试、再确认一次」。
	if got := backend.started.Load(); got != 1 {
		t.Fatalf("delete must start the app first, start calls = %d", got)
	}
}

// TestConflictStartsTheAppOnce 是关键行为：应用没启动时先拉起再重试，只重试一次。
func TestConflictStartsTheAppOnce(t *testing.T) {
	s, backend := newTestServer(t, "")
	backend.conflict.Store(true)

	resp := call(t, s, "list_todos", `{}`)
	if isErrorResult(resp) {
		t.Fatalf("unexpected error: %s", resultText(t, resp))
	}
	if got := backend.started.Load(); got != 1 {
		t.Fatalf("start calls = %d, want 1", got)
	}
	if !strings.Contains(resultText(t, resp), "买牛奶") {
		t.Fatalf("unexpected result: %s", resultText(t, resp))
	}
}

// TestConfirmationConflictIsNotRetried 确认弹窗被拒/超时也是 409，不能被当成
// 「应用没启动」再拉起重试一遍。
func TestConfirmationConflictIsNotRetried(t *testing.T) {
	backend := &fakeBackend{}
	var deletes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			backend.started.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		deletes.Add(1)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"操作未执行：用户当前不在线，无法确认此操作，已取消"}`))
	}))
	t.Cleanup(srv.Close)
	s := &server{api: &apiClient{
		baseURL: srv.URL, token: "tok", project: "/p", cookieName: "clawbench_project", client: srv.Client(),
	}}

	resp := call(t, s, "delete_todo", `{"id":2}`)
	if !isErrorResult(resp) {
		t.Fatal("a declined confirmation must be an error")
	}
	// 删除前的那一次「确保启动」是预期的；被拒之后不能再重试删除。
	if got := backend.started.Load(); got != 1 {
		t.Fatalf("start calls = %d, want 1", got)
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("delete calls = %d, want 1 (no retry after a declined confirmation)", got)
	}
	if text := resultText(t, resp); !strings.Contains(text, "用户当前不在线") {
		t.Fatalf("unexpected message: %s", text)
	}
}

func TestAppNotInstalledIsFriendly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"app not found"}`))
	}))
	t.Cleanup(srv.Close)
	s := &server{api: &apiClient{
		baseURL: srv.URL, token: "tok", project: "/p", cookieName: "clawbench_project", client: srv.Client(),
	}}

	resp := call(t, s, "list_todos", `{}`)
	if !isErrorResult(resp) {
		t.Fatal("missing app must be an error")
	}
	if text := resultText(t, resp); !strings.Contains(text, "未安装") {
		t.Fatalf("unexpected message: %s", text)
	}
}

func TestProjectCookieName(t *testing.T) {
	if got := projectCookieName("http://127.0.0.1:20000"); got != "clawbench_project" {
		t.Fatalf("default port = %q", got)
	}
	if got := projectCookieName("http://127.0.0.1:21999"); got != "cb21999_clawbench_project" {
		t.Fatalf("scoped = %q", got)
	}
}

func TestGetTodo(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := call(t, s, "get_todo", `{"id":2}`)
	if isErrorResult(resp) {
		t.Fatalf("unexpected error: %s", resultText(t, resp))
	}
	if !strings.Contains(resultText(t, resp), "写周报") {
		t.Fatalf("unexpected result: %s", resultText(t, resp))
	}
}

func TestParseIDRejectsInvalid(t *testing.T) {
	if _, err := parseID(json.RawMessage(`{"id":0}`)); err == nil {
		t.Fatal("id=0 must be rejected")
	}
	if _, err := parseID(json.RawMessage(`not json`)); err == nil {
		t.Fatal("invalid arguments must be rejected")
	}
}

func TestPingAndUnknownMethod(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := s.handle(rpcRequest{ID: json.RawMessage(`1`), Method: "ping"})
	if resp.Error != nil {
		t.Fatalf("ping failed: %+v", resp.Error)
	}
	resp = s.handle(rpcRequest{ID: json.RawMessage(`2`), Method: "nope"})
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("unknown method must be -32601: %+v", resp.Error)
	}
}

func TestInitializeDefaultsVersion(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := s.handle(rpcRequest{ID: json.RawMessage(`1`), Method: "initialize"})
	m := resp.Result.(map[string]any)
	if m["protocolVersion"] != "2025-06-18" {
		t.Fatalf("default protocolVersion = %v", m["protocolVersion"])
	}
}

// TestServeLoop 覆盖 stdio 主循环：通知不回包，请求按行回包。
func TestServeLoop(t *testing.T) {
	s, _ := newTestServer(t, "")
	in := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n",
	)
	var out strings.Builder
	if err := s.serve(in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d replies, want 2 (the notification must not be answered): %q", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"protocolVersion"`) || !strings.Contains(lines[1], `"tools"`) {
		t.Fatalf("unexpected replies: %q", out.String())
	}
}

func TestReadCardPrompt(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"card":{"prompt":"CARD","promptScope":"command:cb-todo"}}`)
	if got := readCardPrompt(dir); got != "CARD" {
		t.Fatalf("prompt = %q", got)
	}
	write(`{"card":{"prompt":"CARD","promptScope":"other"}}`)
	if got := readCardPrompt(dir); got != "" {
		t.Fatalf("wrong scope must not be returned: %q", got)
	}
	write(`not json`)
	if got := readCardPrompt(dir); got != "" {
		t.Fatalf("invalid manifest must yield empty: %q", got)
	}
}

func TestResolveAppDir(t *testing.T) {
	dir, err := resolveAppDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "todo-app" {
		t.Fatalf("app dir = %q", dir)
	}
}

func TestLoadToken(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "apps", "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"token":"tok","base_url":"http://127.0.0.1:20000"}`
	if err := os.WriteFile(filepath.Join(root, tokenFileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	tf, err := loadToken(root)
	if err != nil {
		t.Fatal(err)
	}
	if tf.Token != "tok" || tf.BaseURL != "http://127.0.0.1:20000" {
		t.Fatalf("token file = %+v", tf)
	}

	if _, err := loadToken(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing token file must be an error")
	}
}

func TestBusinessMessageFallback(t *testing.T) {
	if got := businessMessage([]byte(`not json`)); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := businessMessage([]byte(`{"message":"m"}`)); got != "m" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveCertDir(t *testing.T) {
	root := t.TempDir()
	if got := resolveCertDir(root); got != filepath.Join(root, "config", "tls") {
		t.Fatalf("default = %q", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "tls:\n  cert_dir: /custom/certs\n"
	if err := os.WriteFile(filepath.Join(root, "config", "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveCertDir(root); got != "/custom/certs" {
		t.Fatalf("custom = %q", got)
	}
}

// TestTLSCertificates 生成一张自签证书，验证加载与 ServerName 选择。
func TestTLSCertificates(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "config", "tls")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"clawbench.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	certs := loadCertificates(dir)
	if len(certs) != 1 {
		t.Fatalf("got %d certificates", len(certs))
	}
	if got := serverNameFor("https://127.0.0.1:20000", certs); got != "clawbench.local" {
		t.Fatalf("server name = %q", got)
	}
	if client := newHTTPClient("https://127.0.0.1:20000", root); client == nil {
		t.Fatal("newHTTPClient returned nil")
	}
	if client := newHTTPClient("http://127.0.0.1:20000", root); client == nil {
		t.Fatal("newHTTPClient returned nil for http")
	}
}

// TestServerNameForIPAndWildcard 覆盖「证书直接覆盖 IP」与「只有通配域名」两条分支。
func TestServerNameForIPAndWildcard(t *testing.T) {
	makeCert := func(t *testing.T, ip net.IP, dns []string) *x509.Certificate {
		t.Helper()
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			DNSNames:     dns,
		}
		if ip != nil {
			tmpl.IPAddresses = []net.IP{ip}
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if got := serverNameFor("https://127.0.0.1:20000", []*x509.Certificate{makeCert(t, net.ParseIP("127.0.0.1"), nil)}); got != "" {
		t.Fatalf("IP-covered cert must not need a ServerName: %q", got)
	}
	if got := serverNameFor("https://127.0.0.1:20000", []*x509.Certificate{makeCert(t, nil, []string{"*.example.com"})}); got != "" {
		t.Fatalf("wildcard-only cert must not be used as ServerName: %q", got)
	}
}

func TestHTTPErrorMessage(t *testing.T) {
	if got := (&httpError{status: 500}).Error(); !strings.Contains(got, "500") {
		t.Fatalf("message = %q", got)
	}
}

func TestFriendlyTodoNotFound(t *testing.T) {
	err := friendly(&httpError{status: http.StatusNotFound, message: "todo not found"})
	if !strings.Contains(err.Error(), "待办不存在") {
		t.Fatalf("message = %q", err)
	}
}

func TestGetAndToggleRejectBadID(t *testing.T) {
	s, _ := newTestServer(t, "")
	for _, name := range []string{"get_todo", "toggle_todo"} {
		if resp := call(t, s, name, `{"id":0}`); !isErrorResult(resp) {
			t.Fatalf("%s must reject id=0", name)
		}
	}
}

func TestCreateTruncatesLongTitle(t *testing.T) {
	s, _ := newTestServer(t, "")
	long := strings.Repeat("字", 300)
	resp := call(t, s, "create_todo", `{"title":"`+long+`"}`)
	if isErrorResult(resp) {
		t.Fatalf("unexpected error: %s", resultText(t, resp))
	}
	var out struct {
		Todo struct {
			Title string `json:"title"`
		} `json:"todo"`
	}
	if err := json.Unmarshal([]byte(resultText(t, resp)), &out); err != nil {
		t.Fatal(err)
	}
	if got := len([]rune(out.Todo.Title)); got != 200 {
		t.Fatalf("title runes = %d, want 200", got)
	}
}

func TestStartFailureAndRetryFailure(t *testing.T) {
	// 拉起失败。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"app is not running"}`))
	}))
	t.Cleanup(srv.Close)
	s := &server{api: &apiClient{baseURL: srv.URL, token: "t", project: "/p", cookieName: "clawbench_project", client: srv.Client()}}
	if text := resultText(t, call(t, s, "list_todos", `{}`)); !strings.Contains(text, "启动也失败") {
		t.Fatalf("message = %q", text)
	}

	// 拉起成功但重试仍失败。
	var calls atomic.Int32
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			w.WriteHeader(http.StatusOK)
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"app is not running"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	t.Cleanup(srv2.Close)
	s2 := &server{api: &apiClient{baseURL: srv2.URL, token: "t", project: "/p", cookieName: "clawbench_project", client: srv2.Client()}}
	if text := resultText(t, call(t, s2, "list_todos", `{}`)); !strings.Contains(text, "仍无法访问") {
		t.Fatalf("message = %q", text)
	}
}

func TestInvalidJSONReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	}))
	t.Cleanup(srv.Close)
	s := &server{api: &apiClient{baseURL: srv.URL, token: "t", project: "/p", cookieName: "clawbench_project", client: srv.Client()}}
	if text := resultText(t, call(t, s, "list_todos", `{}`)); !strings.Contains(text, "cannot parse") {
		t.Fatalf("message = %q", text)
	}
}

func TestRunFailsWithoutToken(t *testing.T) {
	// 测试进程的 appDir 是仓库里的源码目录，往上两层没有 mcp-gateway.json。
	if err := run(); err == nil {
		t.Fatal("run must fail when the token file is missing")
	}
}

func TestFailCallsExit(t *testing.T) {
	orig := exitProcess
	var code int
	exitProcess = func(c int) { code = c }
	t.Cleanup(func() { exitProcess = orig })
	fail(errors.New("boom"))
	if code != 1 {
		t.Fatalf("exit code = %d", code)
	}
}

func TestResolveAppDirPrefersEnv(t *testing.T) {
	t.Setenv("CLAWBENCH_APP_DIR", " /tmp/app ")
	if got, err := resolveAppDir(); err != nil || got != "/tmp/app" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestResolveDataDir(t *testing.T) {
	t.Setenv("CLAWBENCH_DATA_DIR", " /tmp/data ")
	if got := resolveDataDir("/x/apps/todo-app"); got != "/tmp/data" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("CLAWBENCH_DATA_DIR", "")
	// Two levels up from {data}/apps/<id> is the data dir. Build the fixture
	// with filepath.Join so the expectation is the same shape on Windows.
	appDir := filepath.Join("x", "apps", "todo-app")
	if got := resolveDataDir(appDir); got != "x" {
		t.Fatalf("fallback = %q", got)
	}
}

func TestProjectPath(t *testing.T) {
	t.Setenv("CLAWBENCH_PROJECT", " /proj ")
	if got, err := projectPath(); err != nil || got != "/proj" {
		t.Fatalf("got %q, %v", got, err)
	}
	t.Setenv("CLAWBENCH_PROJECT", "")
	if got, err := projectPath(); err != nil || got == "" {
		t.Fatalf("cwd fallback = %q, %v", got, err)
	}
}

func TestServerNameForMatchingHost(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"clawbench.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if got := serverNameFor("https://clawbench.local:20000", []*x509.Certificate{c}); got != "" {
		t.Fatalf("a matching cert must not need a ServerName: %q", got)
	}
}

func TestLoadCertificatesSkipsGarbage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "garbage.pem"), []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")}), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadCertificates(dir); len(got) != 0 {
		t.Fatalf("got %d certificates, want 0", len(got))
	}
}

func TestLoadTokenRejectsBadFiles(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "apps", "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(root, tokenFileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`not json`)
	if _, err := loadToken(appDir); err == nil {
		t.Fatal("invalid JSON must be an error")
	}
	write(`{"token":"","base_url":""}`)
	if _, err := loadToken(appDir); err == nil {
		t.Fatal("an incomplete token file must be an error")
	}
}

func TestServeRejectsInvalidJSON(t *testing.T) {
	s, _ := newTestServer(t, "")
	var out strings.Builder
	if err := s.serve(strings.NewReader("not json\n"), &out); err == nil {
		t.Fatal("invalid JSON must stop the loop with an error")
	}
}

func TestUnknownTool(t *testing.T) {
	s, _ := newTestServer(t, "")
	resp := call(t, s, "nope", `{}`)
	if !isErrorResult(resp) || !strings.Contains(resultText(t, resp), "unknown tool") {
		t.Fatalf("unexpected response: %s", resultText(t, resp))
	}
}

func TestDeleteNotFoundIsFriendly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"todo not found"}`))
	}))
	t.Cleanup(srv.Close)
	s := &server{api: &apiClient{baseURL: srv.URL, token: "t", project: "/p", cookieName: "clawbench_project", client: srv.Client()}}
	if text := resultText(t, call(t, s, "delete_todo", `{"id":9}`)); !strings.Contains(text, "待办不存在") {
		t.Fatalf("message = %q", text)
	}
}

func TestProjectCookieNameInvalidURL(t *testing.T) {
	if got := projectCookieName("://bad"); got != "clawbench_project" {
		t.Fatalf("got %q", got)
	}
}
