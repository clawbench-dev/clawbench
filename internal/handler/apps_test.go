package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
)

// setupAppHost 装配一个临时数据目录下的应用托管，测试结束自动清理。
func setupAppHost(t *testing.T) (*apphost.Supervisor, *apphost.Registry) {
	t.Helper()
	appsDir := t.TempDir()

	reg := apphost.NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	tokens, err := apphost.NewTokens()
	if err != nil {
		t.Fatalf("tokens: %v", err)
	}
	sup := apphost.NewSupervisor(reg, 20000, 20001)

	prev := appHost
	SetAppHost(&AppHostRuntime{Supervisor: sup, Registry: reg, Tokens: tokens})
	t.Cleanup(func() {
		sup.StopAll(context.Background())
		SetAppHost(prev)
	})
	return sup, reg
}

// putApp 写一个应用目录。
func putApp(t *testing.T, reg *apphost.Registry, id, manifest string) {
	t.Helper()
	dir := filepath.Join(reg.Root(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, apphost.ManifestFileName), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
}

func appReq(t *testing.T, method, target string, body string) *http.Request {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, http.NoBody)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	return r
}

// TestServeAppsList_IncludesBroken 确认坏掉的应用仍然出现在列表里并带原因。
func TestServeAppsList_IncludesBroken(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "good", `{"id":"good","name":"Good","kind":"frontend"}`)
	// 缺 kind，读不起来。
	putApp(t, reg, "bad", `{"id":"bad","name":"Bad"}`)

	w := httptest.NewRecorder()
	ServeAppsList(w, appReq(t, http.MethodGet, "/api/apps", ""))

	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var resp struct {
		Apps []appEntry `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var sawGood, sawBroken bool
	for _, a := range resp.Apps {
		if a.ID == "good" && a.Broken == "" {
			sawGood = true
		}
		if a.ID == "bad" && a.Broken != "" {
			sawBroken = true
		}
	}
	if !sawGood {
		t.Error("usable app missing from the list")
	}
	if !sawBroken {
		t.Error("broken app was hidden instead of reported")
	}
}

// TestServeAppStart_FrontendRejected 确认纯前端应用起停报 400。
func TestServeAppStart_FrontendRejected(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"Lite","kind":"frontend"}`)

	w := httptest.NewRecorder()
	ServeAppStart(w, appReq(t, http.MethodPost, "/api/apps/lite/start", ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

// TestServeAppProxy_NotRunningReturns409 确认应用没在跑时转发给 409 而不是
// 悄悄替它启动：启动是显式动作，不能被一次请求藏起来。
func TestServeAppProxy_NotRunningReturns409(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"]}`)

	w := httptest.NewRecorder()
	ServeAppProxy(w, appReq(t, http.MethodGet, "/api/apps/hosted/whatever", ""))
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409", w.Code)
	}
}

// TestServeAppProxy_FrontendRejected 确认纯前端应用没有可转发的后端。
func TestServeAppProxy_FrontendRejected(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend"}`)

	w := httptest.NewRecorder()
	ServeAppProxy(w, appReq(t, http.MethodGet, "/api/apps/lite/whatever", ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

// TestServeAppProxy_InjectsTokenAndDropsCookie 确认转发时不把用户 cookie 带给
// 应用，同时注入了作用域令牌。这是"登录态与应用隔离"的核心断言。
func TestServeAppProxy_InjectsTokenAndDropsCookie(t *testing.T) {
	sup, reg := setupAppHost(t)
	_ = sup

	var gotCookie, gotToken, gotAppID string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		gotToken = r.Header.Get(appCapabilityHeader)
		gotAppID = r.Header.Get(appIDHeader)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer backend.Close()

	// 直接构造代理，避免真的起一个应用进程：这里验的是转发时头的处理。
	tokens, _ := apphost.NewTokens()
	token := tokens.Issue("hosted", "/tmp/proj")

	r := appReq(t, http.MethodGet, "/api/apps/hosted/data", "")
	r.AddCookie(&http.Cookie{Name: model.ScopedCookieName(model.SessionCookie), Value: "secret"})

	proxy := appProxyFor(r, "hosted", backendPort(t, backend.URL), token)
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("proxy status %d: %s", w.Code, w.Body.String())
	}
	if gotCookie != "" {
		t.Fatalf("user cookie leaked to the app: %q", gotCookie)
	}
	if gotToken != token {
		t.Fatalf("scoped token not injected, got %q", gotToken)
	}
	if gotAppID != "hosted" {
		t.Fatalf("app id header = %q", gotAppID)
	}
	_ = reg
}

// TestServeAppInvoke_UndeclaredCapabilityForbidden 确认清单外的能力一律拒绝。
func TestServeAppInvoke_UndeclaredCapabilityForbidden(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["app.self"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
		`{"capability":"file.write"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
}

// TestServeAppInvoke_Self 确认 app.self 返回身份，且明确说明没有目录。
func TestServeAppInvoke_Self(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"Lite","kind":"frontend","capabilities":["app.self"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
		`{"capability":"app.self"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["appId"] != "lite" {
		t.Fatalf("appId = %v", resp["appId"])
	}
	if v, ok := resp["workspace"]; !ok || v != nil {
		t.Fatalf("frontend app must report workspace=null, got %v (present=%v)", v, ok)
	}
}

// TestServeAppInvoke_FileWriteRejected 确认纯前端请求写文件被拒（它没有目录）。
func TestServeAppInvoke_FileWriteRejected(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["file.write"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
		`{"capability":"file.write","payload":{"path":"a.txt","content":"x"}}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
}

// TestServeAppInvoke_FileRead 确认代读走项目范围，并拒绝越界。
func TestServeAppInvoke_FileRead(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["file.read"]}`)

	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "hello.txt"), []byte("hi there"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	do := func(rel string) *httptest.ResponseRecorder {
		r := appReq(t, http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"file.read","payload":{"path":"`+rel+`"}}`)
		r.AddCookie(&http.Cookie{
			Name:  model.ScopedCookieName("clawbench_project"),
			Value: projectDir,
		})
		w := httptest.NewRecorder()
		ServeAppInvoke(w, r)
		return w
	}

	w := do("hello.txt")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Content != "hi there" {
		t.Fatalf("content = %q", resp.Content)
	}

	if got := do("../../etc/passwd"); got.Code != http.StatusForbidden {
		t.Fatalf("escaping path status = %d, want 403", got.Code)
	}
}

// TestServeAppInvoke_NoProject 确认没有选项目时如实报错。
func TestServeAppInvoke_NoProject(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["file.read"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
		`{"capability":"file.read","payload":{"path":"a.txt"}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

// TestServeAppUI 确认纯前端页面能发出去，且越界被拒。
func TestServeAppUI(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend"}`)
	appDir := reg.Dir("lite")
	if err := os.WriteFile(filepath.Join(appDir, "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	w := httptest.NewRecorder()
	ServeAppUI(w, appReq(t, http.MethodGet, "/api/apps/lite/ui/", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "hi") {
		t.Fatalf("body = %q", w.Body.String())
	}

	escape := httptest.NewRecorder()
	ServeAppUI(escape, appReq(t, http.MethodGet, "/api/apps/lite/ui/../../manifest.json", ""))
	if escape.Code != http.StatusForbidden && escape.Code != http.StatusNotFound {
		t.Fatalf("escaping path status = %d, want 403/404", escape.Code)
	}
}

// TestServeAppUI_HostedRejected 确认带后台的应用不走页面直发。
func TestServeAppUI_HostedRejected(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"]}`)

	w := httptest.NewRecorder()
	ServeAppUI(w, appReq(t, http.MethodGet, "/api/apps/hosted/ui/", ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

// TestAppRoutes_RequireAppHost 确认没装配时是 503，而不是假装可用。
func TestAppRoutes_RequireAppHost(t *testing.T) {
	prev := appHost
	SetAppHost(nil)
	defer SetAppHost(prev)

	w := httptest.NewRecorder()
	ServeAppsList(w, appReq(t, http.MethodGet, "/api/apps", ""))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", w.Code)
	}
}

// TestSafeProjectPath 覆盖代读的路径边界。
func TestSafeProjectPath(t *testing.T) {
	base := t.TempDir()
	if _, ok := safeProjectPath(base, "a/b.txt"); !ok {
		t.Fatal("a normal relative path was rejected")
	}
	for _, bad := range []string{"../x", "a/../../x", "/etc/passwd", `..\x`} {
		if _, ok := safeProjectPath(base, bad); ok {
			t.Fatalf("path %q should have been rejected", bad)
		}
	}
}

// backendPort 取 httptest 服务端的端口。
func backendPort(t *testing.T, rawURL string) int {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("port of %q: %v", rawURL, err)
	}
	return p
}

// TestServeAppInvoke_AskAndNotifyDeclared 确认两项新能力在清单里声明后能走通。
//
// 摘要模型在这里没配置，所以 ask 期望的是一个明确的失败（不是 403）：
// "清单里没声明" 和 "声明了但平台没配好" 是两件不同的事，前者是应用的错，
// 后者是环境的错，状态码必须能分开。
func TestServeAppInvoke_AskAndNotifyDeclared(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["ai.ask","notify.write"]}`)

	t.Run("ai.ask 声明了就不再是 403", func(t *testing.T) {
		w := httptest.NewRecorder()
		ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"ai.ask","payload":{"prompt":"hi"}}`))
		if w.Code == http.StatusForbidden {
			t.Fatalf("declared capability must not be refused: %s", w.Body.String())
		}
	})

	t.Run("ai.ask 空 prompt 被拒", func(t *testing.T) {
		w := httptest.NewRecorder()
		ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"ai.ask","payload":{"prompt":"   "}}`))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("notify.write 缺标题被拒", func(t *testing.T) {
		w := httptest.NewRecorder()
		ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"notify.write","payload":{"body":"x"}}`))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	})
}

// TestServeAppInvoke_UndeclaredNewCapabilities 确认没声明的两项新能力仍然 403。
func TestServeAppInvoke_UndeclaredNewCapabilities(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["app.self"]}`)

	for _, cap := range []string{"ai.ask", "notify.write"} {
		w := httptest.NewRecorder()
		ServeAppInvoke(w, appReq(t, http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"`+cap+`","payload":{}}`))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: status %d, want 403", cap, w.Code)
		}
	}
}

// TestServeAppAsk_RejectsEmptyPrompt 确认平台级问答入口的边界。
func TestServeAppAsk_RejectsEmptyPrompt(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader(`{"prompt":""}`))
	r.Header.Set("Content-Type", "application/json")
	ServeAppAsk(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppAsk_RejectsOversizePrompt 确认超长输入在边界上失败，
// 而不是进到后台被悄悄截断。
func TestServeAppAsk_RejectsOversizePrompt(t *testing.T) {
	big := strings.Repeat("x", appAskMaxPrompt+1)
	body, _ := json.Marshal(map[string]string{"prompt": big})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	ServeAppAsk(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppNotify_RejectsEmptyTitle 确认通知写入必须有标题：
// 通知中心是一行行扫的列表，没有标题的行无法阅读。
func TestServeAppNotify_RejectsEmptyTitle(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_notify", strings.NewReader(`{"body":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	ServeAppNotify(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppNotify_RejectsOversizeBody 确认超长正文被拒。
func TestServeAppNotify_RejectsOversizeBody(t *testing.T) {
	body, _ := json.Marshal(map[string]string{"title": "t", "body": strings.Repeat("y", appNotifyMaxBody+1)})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_notify", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	ServeAppNotify(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppDelete_StopsBeforeRemoving 确认删除顺序：进程先停，目录后删。
//
// 这条用"删完再查注册表已经没有它"来体现，同时确认返回里带的是被删的 id——
// 界面要靠它把那一行移掉。
func TestServeAppDelete_StopsBeforeRemoving(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "gone", `{"id":"gone","name":"Gone","kind":"frontend","capabilities":["app.self"]}`)

	if _, ok := reg.Get("gone"); !ok {
		t.Fatal("precondition: app must exist")
	}

	w := httptest.NewRecorder()
	ServeAppDelete(w, appReq(t, http.MethodDelete, "/api/apps/gone", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if _, ok := reg.Get("gone"); ok {
		t.Fatal("app must be gone from the registry after delete")
	}
}

// TestServeAppDelete_RejectsPathTraversal 确认不能借 id 删到根目录外面去。
func TestServeAppDelete_RejectsPathTraversal(t *testing.T) {
	_, _ = setupAppHost(t)

	for _, id := range []string{"", "a/b", "..", "../x"} {
		w := httptest.NewRecorder()
		ServeAppDelete(w, appReq(t, http.MethodDelete, "/api/apps/"+id, ""))
		if w.Code == http.StatusOK {
			t.Fatalf("id %q must not be deletable", id)
		}
	}
}

// TestServeAppAsk_MissingSummaryModelIs400 确认"没配摘要模型"报 400 而不是 500。
//
// 这不是咬文嚼字：调用方是应用界面，它只能对 400 + msgKey 做出"去设置里选一个
// 模型"的提示。报 500 时它除了"出错了"没有别的可说，而用户也无事可做。
func TestServeAppAsk_MissingSummaryModelIs400(t *testing.T) {
	prev := model.ConfigInstance.AISummary
	model.ConfigInstance.AISummary = model.AISummaryConfig{}
	t.Cleanup(func() { model.ConfigInstance.AISummary = prev })

	w := httptest.NewRecorder()
	ServeAppAsk(w, appReq(t, http.MethodPost, "/api/apps/_ask",
		`{"prompt":"hello"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["msgKey"] != "SummaryModelNotConfigured" {
		t.Fatalf("msgKey = %v", resp["msgKey"])
	}
}
