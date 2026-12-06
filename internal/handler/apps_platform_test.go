package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
)

// appPlatformReq 构造一个平台级能力 POST 请求（带 appId 的 body）。
func appPlatformReq(t *testing.T, path, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	// 带后台的平台接口只认应用令牌：业务字段写明把它算到哪个应用身上。
	var v struct {
		AppID string `json:"appId"`
	}
	if err := json.Unmarshal([]byte(body), &v); err == nil && v.AppID != "" {
		r.Header.Set(appCapabilityHeader, issueTestToken(v.AppID, "/tmp"))
	}
	return r
}

// --- 分享 ---

// TestServeAppShare_RejectsEscape 确认路径不能跑出 workspace。
func TestServeAppShare_RejectsEscape(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run"]}`)

	for _, bad := range []string{"../../etc/passwd", "../other/file.txt", `..\\x`} {
		w := httptest.NewRecorder()
		ServeAppShare(w, appPlatformReq(t, "/api/apps/_share",
			`{"appId":"app1","payload":{"path":"`+bad+`"}}`))
		if w.Code != http.StatusForbidden {
			t.Fatalf("path %q: status %d, want 403 (%s)", bad, w.Code, w.Body.String())
		}
	}
}

// TestServeAppShare_MissingFile 确认 workspace 里不存在的文件不会凭空建链接。
func TestServeAppShare_MissingFile(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run"]}`)

	w := httptest.NewRecorder()
	ServeAppShare(w, appPlatformReq(t, "/api/apps/_share",
		`{"appId":"app1","payload":{"path":"nope.txt"}}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppShare_UnknownApp 确认归属必须是真实应用。
func TestServeAppShare_UnknownApp(t *testing.T) {
	setupAppHost(t)
	w := httptest.NewRecorder()
	ServeAppShare(w, appPlatformReq(t, "/api/apps/_share",
		`{"appId":"ghost","payload":{"path":"a.txt"}}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppShare_EmptyAppID 确认 appId 是必填的：没有它这条调用无从归属。
func TestServeAppShare_EmptyAppID(t *testing.T) {
	setupAppHost(t)
	w := httptest.NewRecorder()
	ServeAppShare(w, appPlatformReq(t, "/api/apps/_share",
		`{"payload":{"path":"a.txt"}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}

// --- 脚本 ---

// TestServeAppScript_FrontendHasNoWorkspace 确认纯前端跑不了脚本。
func TestServeAppScript_FrontendHasNoWorkspace(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["script.run"]}`)

	w := httptest.NewRecorder()
	ServeAppScript(w, appPlatformReq(t, "/api/apps/_script",
		`{"appId":"lite","payload":{"script":"echo hi"}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "no workspace") {
		t.Fatalf("error must say why: %s", w.Body.String())
	}
}

// TestServeAppScript_RejectsEmpty 确认空脚本不执行。
func TestServeAppScript_RejectsEmpty(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run"]}`)
	if err := os.MkdirAll(filepath.Join(reg.Dir("app1"), "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	ServeAppScript(w, appPlatformReq(t, "/api/apps/_script",
		`{"appId":"app1","payload":{"script":"   "}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppScript_RunsInWorkspace 确认脚本真的在 workspace 里跑，且工作目录
// 就是它自己的那一层——不是仓库根，也不是别处。
func TestServeAppScript_RunsInWorkspace(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run"]}`)
	ws := filepath.Join(reg.Dir("app1"), "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	ServeAppScript(w, appPlatformReq(t, "/api/apps/_script",
		`{"appId":"app1","payload":{"script":"pwd"}}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Outcome string `json:"outcome"`
		Stdout  string `json:"stdout"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// 不同平台的符号链接会改写 pwd 的前缀（macOS 上 /var → /private/var），
	// 所以比对结尾而不是全等。
	if !strings.Contains(resp.Stdout, filepath.Base(filepath.Dir(ws))) {
		t.Fatalf("script must run inside the workspace, stdout = %q (workspace %q)", resp.Stdout, ws)
	}
}

// TestServeAppScript_TruncatesOutput 确认超长输出被截断而不是原样返回。
func TestTruncateOutput(t *testing.T) {
	long := strings.Repeat("x", appScriptMaxOutput+100)
	got := truncateOutput(long)
	if len(got) > appScriptMaxOutput+32 {
		t.Fatalf("output not truncated: %d bytes", len(got))
	}
	if !strings.HasSuffix(got, "(truncated)") {
		t.Fatalf("truncation must be visible in the string: %q", got[len(got)-20:])
	}
	if truncateOutput("short") != "short" {
		t.Fatal("short output must pass through unchanged")
	}
}

// --- 聊天区注入 ---

// TestServeAppChatInject_QueuesWithoutSending 确认它只排队、不发送。
func TestServeAppChatInject_QueuesWithoutSending(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run","chat.inject"]}`)

	w := httptest.NewRecorder()
	ServeAppChatInject(w, appPlatformReq(t, "/api/apps/_chat/inject",
		`{"appId":"app1","payload":{"text":"一段要被放进输入框的话"}}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["sent"] != false {
		t.Fatalf("inject must never claim the message was sent: %v", resp["sent"])
	}
	if resp["queued"] != true {
		t.Fatalf("queued = %v", resp["queued"])
	}
}

// TestServeAppChatInject_RejectsEmpty 确认空文字不排队（否则用户会看到输入框
// 被"清空"了一次却什么都没发生）。
func TestServeAppChatInject_RejectsEmpty(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run","chat.inject"]}`)

	w := httptest.NewRecorder()
	ServeAppChatInject(w, appPlatformReq(t, "/api/apps/_chat/inject",
		`{"appId":"app1","payload":{"text":"  "}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}

// --- 纯前端代发：chat.inject ---

// TestServeAppInvoke_ChatInject 确认纯前端能通过代发把文字放进聊天框（不发送）。
func TestServeAppInvoke_ChatInject(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["chat.inject"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appPlatformReq(t, "/api/apps/lite/invoke",
		`{"capability":"chat.inject","payload":{"text":"放进输入框"}}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["sent"] != false {
		t.Fatalf("chat.inject must never claim to have sent: %v", resp["sent"])
	}
}

// TestServeAppInvoke_ChatInjectEmpty 确认空文字不排队。
func TestServeAppInvoke_ChatInjectEmpty(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["chat.inject"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appPlatformReq(t, "/api/apps/lite/invoke",
		`{"capability":"chat.inject","payload":{"text":""}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}

// --- 应用令牌通道 ---

// TestAppRequestAllowed_RejectsWithoutLoginOrToken 确认两条路都没有就 401。
func TestAppRequestAllowed_RejectsWithoutLoginOrToken(t *testing.T) {
	setupAppHost(t)
	// 配一个会话令牌：没有它时服务端是"开放访问"（不设密码谁都能用），
	// 那样任何请求都会被放行，这条断言就没有意义了。
	prevToken := model.CookieToken
	model.CookieToken = "test-cookie-token"
	t.Cleanup(func() { model.CookieToken = prevToken })
	w := httptest.NewRecorder()
	if appRequestAllowed(w, httptest.NewRequest(http.MethodPost, "/api/apps/_ask", http.NoBody)) {
		t.Fatal("must not allow a request with neither a session nor an app token")
	}
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", w.Code)
	}
}

// TestAppRequestAllowed_RejectsForgedToken 确认伪造的令牌进不来。
func TestAppRequestAllowed_RejectsForgedToken(t *testing.T) {
	setupAppHost(t)
	prevToken := model.CookieToken
	model.CookieToken = "test-cookie-token"
	t.Cleanup(func() { model.CookieToken = prevToken })
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", http.NoBody)
	r.Header.Set(appCapabilityHeader, "deadbeef.notarealsignature")
	w := httptest.NewRecorder()
	if appRequestAllowed(w, r) {
		t.Fatal("a forged token must not pass")
	}
}

// TestAppRequestAllowed_TokenNeedsProject 确认有效令牌也必须带着项目归属。
//
// 项目是**签发时**绑进令牌的，请求头里写什么都补不上：应用没有 cookie，如果
// 项目由它自报，任何应用都能声称自己在另一个项目里。
func TestAppRequestAllowed_TokenNeedsProject(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run"]}`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", http.NoBody)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("app1", ""))
	r.Header.Set(appProjectHeader, "/tmp/somewhere") // 自报的项目不算数
	w := httptest.NewRecorder()
	if appRequestAllowed(w, r) {
		t.Fatal("a valid token without a project context must not pass")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
}

// TestAppRequestAllowed_TokenWithProjectPasses 确认令牌里带项目就能通过。
func TestAppRequestAllowed_TokenWithProjectPasses(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["share.link","script.run"]}`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", http.NoBody)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("app1", "/tmp/proj"))
	w := httptest.NewRecorder()
	if !appRequestAllowed(w, r) {
		t.Fatalf("a valid token with a project must pass, got %d: %s", w.Code, w.Body.String())
	}
}

// TestAppTokenAllowed_UsesBoundProject 确认令牌路径上的项目来自令牌，而不是
// 请求头或调用方自己塞的 cookie。
//
// 应用知道平台地址，可以随便写 Cookie 与 X-ClawBench-Project；如果这些能决定
// 项目，它就等于能替用户在任何项目里建任务、写通知。
func TestAppTokenAllowed_UsesBoundProject(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"]}`)

	var seen string
	h := appTokenAllowed(func(w http.ResponseWriter, r *http.Request) {
		seen = middleware.GetProjectFromCookie(r)
	})

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", http.NoBody)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("app1", "/tmp/real"))
	r.Header.Set(appProjectHeader, "/tmp/forged")
	r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: url.QueryEscape("/tmp/cookie-forged")})
	h(httptest.NewRecorder(), r)

	// 生产路径会归一化（Windows 换盘符/分隔符、macOS 解 /var 链接），比较
	// 归一化后的值而不是字面量。
	if want := model.NormalizeProjectPath("/tmp/real"); seen != want {
		t.Fatalf("project = %q, want the token's %q", seen, want)
	}
}

// TestDecodePlatformRequest_TokenAppIDMismatch 确认应用 A 的令牌不能操作应用 B。
func TestDecodePlatformRequest_TokenAppIDMismatch(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["script.run"]}`)
	putApp(t, reg, "app2", `{"id":"app2","name":"B","kind":"hosted","command":["./x"],"capabilities":["script.run"]}`)

	r := appPlatformReq(t, "/api/apps/_script",
		`{"appId":"app2","payload":{"script":"echo hi"}}`)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("app1", "/tmp/proj"))
	w := httptest.NewRecorder()
	var req appPlatformRequest
	if decodePlatformRequest(w, r, &req) {
		t.Fatal("a token for app1 must not act as app2")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppScript_RequiresCapability 确认清单里没声明 script.run 就跑不了脚本。
//
// 浏览器（登录态）也一样查：它读的是同一份清单，只查令牌那条等于留了后门。
func TestServeAppScript_RequiresCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "plain", `{"id":"plain","name":"P","kind":"hosted","command":["./x"]}`)
	if err := os.MkdirAll(filepath.Join(reg.Dir("plain"), "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	ServeAppScript(w, appPlatformReq(t, "/api/apps/_script",
		`{"appId":"plain","payload":{"script":"echo hi"}}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppShare_RequiresCapability 同上：没声明 share.link 就不能建分享链接。
func TestServeAppShare_RequiresCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "plain", `{"id":"plain","name":"P","kind":"hosted","command":["./x"]}`)
	ws := filepath.Join(reg.Dir("plain"), "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	ServeAppShare(w, appPlatformReq(t, "/api/apps/_share",
		`{"appId":"plain","payload":{"path":"a.txt"}}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

// TestDecodePlatformRequest_RejectsOversizedBody 确认能力接口有请求体上限：
// 一个写坏的应用不能把整段大文件塞进 payload、让解码器按需读进内存。
func TestDecodePlatformRequest_RejectsOversizedBody(t *testing.T) {
	setupAppHost(t)
	body := `{"appId":"app1","payload":"` + strings.Repeat("a", appPlatformMaxBody) + `"}`
	w := httptest.NewRecorder()
	var req appPlatformRequest
	if decodePlatformRequest(w, appPlatformReq(t, "/api/apps/_script", body), &req) {
		t.Fatal("oversized body must be rejected")
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}
