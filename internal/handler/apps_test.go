package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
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
	putApp(t, reg, "good", `{"id":"good","name":"Good"}`)
	// id 与目录名不一致，读不起来。以前这里用"缺 kind"制造坏应用，但 kind
	// 现在由 command 推导，缺它不再算错——所以换一个真正不成立的条件。
	putApp(t, reg, "bad", `{"id":"mismatch","name":"Bad"}`)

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

// TestServeAppsList_RescansDisk 确认"把目录放进去"之后不需要重启服务就能看见。
//
// 这里刻意**不**调 reg.Reload：装应用的用户不会去碰注册表，他只会在数据目录里
// 放一个文件夹，然后刷新界面。
func TestServeAppsList_RescansDisk(t *testing.T) {
	_, reg := setupAppHost(t)

	// 先确认初始是空的。
	w := httptest.NewRecorder()
	ServeAppsList(w, appReq(t, http.MethodGet, "/api/apps", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if got := w.Body.String(); !strings.Contains(got, `"apps":[]`) {
		t.Fatalf("expected an empty list, got %s", got)
	}

	dir := filepath.Join(reg.Root(), "late")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest := `{"id":"late","name":"Late","kind":"frontend"}`
	if err := os.WriteFile(filepath.Join(dir, apphost.ManifestFileName), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w = httptest.NewRecorder()
	ServeAppsList(w, appReq(t, http.MethodGet, "/api/apps", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"id":"late"`) {
		t.Fatalf("app added on disk did not appear without a restart: %s", w.Body.String())
	}
}

// TestServeAppsList_IncludesVersion: the app version travels with the list so
// the chat can bust the welcome module cache after an upgrade without asking
// for the detail endpoint. Decode the entry by id — a bare substring match
// would also pass if the version ended up on the wrong app or field.
func TestServeAppsList_IncludesVersion(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "ver", `{"id":"ver","name":"Ver","kind":"frontend","version":"2.3.4"}`)
	putApp(t, reg, "plain", `{"id":"plain","name":"Plain","kind":"frontend"}`)

	w := httptest.NewRecorder()
	ServeAppsList(w, appReq(t, http.MethodGet, "/api/apps", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var body struct {
		Apps []struct {
			ID      string `json:"id"`
			Version string `json:"version"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := map[string]string{}
	for _, a := range body.Apps {
		got[a.ID] = a.Version
	}
	if got["ver"] != "2.3.4" {
		t.Fatalf("version for ver = %q, want 2.3.4 (body %s)", got["ver"], w.Body.String())
	}
	if got["plain"] != "" {
		t.Fatalf("plain should have no version, got %q", got["plain"])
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

// TestServeAppInvoke_FileWrite 确认纯前端应用也能写当前项目里的文件。
func TestServeAppInvoke_FileWrite(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["file.write"]}`)

	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := withProjectCookie(appReq(t, http.MethodPost, "/api/apps/lite/invoke",
		`{"capability":"file.write","payload":{"path":"notes/a.md","content":"hello"}}`), projectDir)
	w := httptest.NewRecorder()
	ServeAppInvoke(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", w.Code, w.Body.String())
	}
	data, err := os.ReadFile(filepath.Join(projectDir, "notes", "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("content = %q, want hello", data)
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
		withProjectCookie(r, projectDir)
		w := httptest.NewRecorder()
		testRouter(r).ServeHTTP(w, r)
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

// TestServeAppUI_HostedServedByPlatform 确认带后台的应用页面也由平台发。
//
// 与 apps_paths_test.go 的 TestServeAppUI_ServesPagesForBothKinds 同一件事，
// 这里从"应用没跑起来"的角度再确认一次：页面不再依赖进程是否在跑——页面是
// 平台从目录里读出来的，进程只提供接口。
func TestServeAppUI_HostedServedByPlatform(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","command":["true"]}`)
	dir := reg.Dir("hosted")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<p>hi</p>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 进程没在跑，页面照样发得出来。
	w := httptest.NewRecorder()
	ServeAppUI(w, appReq(t, http.MethodGet, "/api/apps/hosted/ui/", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200（页面由平台发，不该等进程）", w.Code)
	}
	if !strings.Contains(w.Body.String(), "hi") {
		t.Fatalf("body %q", w.Body.String())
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
	// 绝对路径的写法随平台变：Windows 上 "/etc/passwd" 是"当前盘下的路径"，
	// 拼进 base 仍然在里面，拒绝它反而是错的。
	for _, bad := range []string{"../x", "a/../../x", `..\x`, handlerAbsolutePath()} {
		if _, ok := safeProjectPath(base, bad); ok {
			t.Fatalf("path %q should have been rejected", bad)
		}
	}
}

// TestSafeProjectPathRejectsSymlinkEscape 确认项目里指向外部的符号链接不算
// "项目内的文件"。
//
// 回归：词法检查挡不住链接。曾经 app 代读用的是本地拼的检查，项目里放一个
// link.txt -> /etc/passwd，应用就能把整台机器的文件读给用户看。
func TestSafeProjectPathRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if abs, ok := safeProjectPath(base, "link.txt"); ok {
		t.Fatalf("symlink escaping the project was accepted as %q", abs)
	}

	// 指回项目内部的链接照常可读：拒绝的是越界，不是链接。
	inside := filepath.Join(base, "real.txt")
	if err := os.WriteFile(inside, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, filepath.Join(base, "inner.txt")); err != nil {
		t.Fatal(err)
	}
	if _, ok := safeProjectPath(base, "inner.txt"); !ok {
		t.Fatal("a symlink that stays inside the project must be readable")
	}
}

// TestServeAppProxy_StripsCallerSuppliedPlatformHeaders 确认调用方伪造的
// X-ClawBench-* 头不会到达应用。
//
// 这族的语义是"平台告诉应用它被谁调用、在哪个项目里"。调用方自己写一个
// X-ClawBench-Project 就能让应用以为自己在另一个项目里——项目隔离从这一层破掉。
func TestServeAppProxy_StripsCallerSuppliedPlatformHeaders(t *testing.T) {
	setupAppHost(t)

	var gotToken, gotProject string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get(appCapabilityHeader)
		gotProject = r.Header.Get(appProjectHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	tokens, _ := apphost.NewTokens()
	project := t.TempDir()
	realToken := tokens.Issue("hosted", project)

	r := appReq(t, http.MethodGet, "/api/apps/hosted/data", "")
	r.Header.Set(appCapabilityHeader, "forged-token")
	r.Header.Set(appProjectHeader, "/etc")
	withProjectCookie(r, project)

	proxy := appProxyFor(r, "hosted", backendPort(t, backend.URL), realToken)
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("proxy status %d: %s", w.Code, w.Body.String())
	}
	if gotToken != realToken {
		t.Fatalf("the app saw the caller's forged token: %q", gotToken)
	}
	// 项目路径会经过 NormalizeProjectPath（macOS 解 /var 链接、Windows 换盘符
	// 与分隔符），比较生产口径归一化后的值。
	wantProject := model.NormalizeProjectPath(project)
	if gotProject != wantProject {
		t.Fatalf("the app saw a forged project %q, want %q", gotProject, wantProject)
	}
}

// TestServeAppInvoke_RejectsAppToken 确认应用令牌不能走 invoke。
//
// invoke 的语义是"平台以当前登录用户身份代发"；令牌只回答"哪个应用在调"，
// 不回答"是谁在用"，放行等于让一个带后台的应用绕到它本来拿不到的能力。
func TestServeAppInvoke_RejectsAppToken(t *testing.T) {
	rt, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["app.self"]}`)
	_ = rt

	r := appReq(t, http.MethodPost, "/api/apps/lite/invoke", `{"capability":"app.self"}`)
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("lite", t.TempDir()))

	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403: %s", w.Code, w.Body.String())
	}
}

// TestServeAppStatus_ReportsRuntime 确认状态查询返回运行态（未启动时是 stopped）。
func TestServeAppStatus_ReportsRuntime(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"]}`)

	w := httptest.NewRecorder()
	ServeAppStatus(w, appReq(t, http.MethodGet, "/api/apps/hosted/status", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var rt apphost.Runtime
	if err := json.Unmarshal(w.Body.Bytes(), &rt); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rt.AppID != "hosted" || rt.State != apphost.StateStopped {
		t.Fatalf("runtime = %+v", rt)
	}

	// 不存在报 404，而不是一个 stopped 的假运行态。
	w2 := httptest.NewRecorder()
	ServeAppStatus(w2, appReq(t, http.MethodGet, "/api/apps/nope/status", ""))
	if w2.Code != http.StatusNotFound {
		t.Fatalf("unknown app status = %d, want 404", w2.Code)
	}
}

// TestServeAppStop_NotRunningIsIdempotent 确认停一个没在跑的应用是成功且
// 幂等的（界面可能重复点）。
func TestServeAppStop_NotRunningIsIdempotent(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"]}`)

	for i := range 2 {
		w := httptest.NewRecorder()
		ServeAppStop(w, appReq(t, http.MethodPost, "/api/apps/hosted/stop", ""))
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: status %d: %s", i, w.Code, w.Body.String())
		}
	}
}

// TestServeAppProxy_StreamsIncrementally 确认转发设了 FlushInterval：
// 应用的流式响应要一块块到达，而不是攒到最后一起给。
func TestServeAppProxy_StreamsIncrementally(t *testing.T) {
	setupAppHost(t)

	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: first\n\n"))
		w.(http.Flusher).Flush()
		<-release
		_, _ = w.Write([]byte("data: second\n\n"))
	}))
	defer backend.Close()
	defer close(release)

	tokens, _ := apphost.NewTokens()
	r := appReq(t, http.MethodGet, "/api/apps/hosted/stream", "")
	proxy := appProxyFor(r, "hosted", backendPort(t, backend.URL), tokens.Issue("hosted", ""))

	srv := httptest.NewServer(proxy)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/apps/hosted/stream")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 第一块必须在第二块产生之前就到达；读不到就说明被整体缓冲了。
	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf)
	if err != nil {
		t.Fatalf("read first chunk: %v", err)
	}
	if !strings.Contains(string(buf[:n]), "first") {
		t.Fatalf("first chunk = %q", buf[:n])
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
// 通用辅助模型在这里没配置，所以 ask 期望的是一个明确的失败（不是 403）：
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
	beginAskFixture(t)
	w := httptest.NewRecorder()
	r := askRequest("/api/apps/_ask", `{"prompt":""}`)
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppAsk_RejectsOversizePrompt 确认超长输入在边界上失败，
// 而不是进到后台被悄悄截断。
func TestServeAppAsk_RejectsOversizePrompt(t *testing.T) {
	beginAskFixture(t)
	big := strings.Repeat("x", appAskMaxPrompt+1)
	body, _ := json.Marshal(map[string]string{"prompt": big})
	w := httptest.NewRecorder()
	r := askRequest("/api/apps/_ask", string(body))
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppNotify_RejectsEmptyTitle 确认通知写入必须有标题：
// 通知中心是一行行扫的列表，没有标题的行无法阅读。
func TestServeAppNotify_RejectsEmptyTitle(t *testing.T) {
	notifyFixture(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_notify", strings.NewReader(`{"body":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppNotify_RejectsOversizeBody 确认超长正文被拒。
func TestServeAppNotify_RejectsOversizeBody(t *testing.T) {
	notifyFixture(t)
	w := httptest.NewRecorder()
	testRouter(backendReq("notify-app", "/api/apps/_notify",
		`{"title":"t","body":"`+strings.Repeat("y", appNotifyMaxBody+1)+`"}`)).ServeHTTP(w,
		backendReq("notify-app", "/api/apps/_notify",
			`{"title":"t","body":"`+strings.Repeat("y", appNotifyMaxBody+1)+`"}`))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppDelete_StopsBeforeRemoving 确认删除顺序：进程先停，目录后删。
//
// 反过来的后果是孤儿进程：目录没了，平台再也找不到它，而它继续占着端口。
func TestServeAppDelete_StopsBeforeRemoving(t *testing.T) {
	sup, reg := setupAppHost(t)
	putApp(t, reg, "gone", `{"id":"gone","name":"Gone","kind":"hosted","command":["sleep","60"]}`)

	if _, ok := reg.Get("gone"); !ok {
		t.Fatal("precondition: app must exist")
	}
	if _, err := sup.Start(context.Background(), "gone"); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := sup.Runtime("gone").PID
	if pid == 0 {
		t.Fatal("precondition: the app must be running")
	}

	w := httptest.NewRecorder()
	ServeAppDelete(w, appReq(t, http.MethodDelete, "/api/apps/gone", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if _, ok := reg.Get("gone"); ok {
		t.Fatal("app must be gone from the registry after delete")
	}
	// 停是真的停了：运行态回到 stopped。注册表在 Reload 后已经不认这个 id，
	// 所以用托管器的运行态判断，而不是"端口不通"（端口可能被别的进程复用）。
	if got := sup.Runtime("gone").State; got != apphost.StateStopped {
		t.Fatalf("runtime after delete = %q, want stopped", got)
	}
	// 进程也要真的没了（不只是登记表改了）。SIGKILL 之后它会短暂处于僵尸态
	// （状态 Z），然后被 wait 回收；所以"已退出"= 文件消失或状态 Z，轮询到
	// 这一步为止而不是立刻断言——杀掉与回收之间总有几毫秒。
	assertProcessExits(t, pid, 5*time.Second)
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

// TestServeAppAsk_MissingSummaryModelIs400 确认"没配通用辅助模型"报 400 而不是 500。
//
// 这不是咬文嚼字：调用方是应用界面，它只能对 400 + msgKey 做出"去设置里选一个
// 模型"的提示。报 500 时它除了"出错了"没有别的可说，而用户也无事可做。
func TestServeAppAsk_MissingSummaryModelIs400(t *testing.T) {
	beginAskFixture(t)
	prev := model.ConfigInstance.HelperModel
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })

	w := httptest.NewRecorder()
	ServeAppAsk(w, askRequest("/api/apps/_ask", `{"prompt":"hello"}`))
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

// TestServeAppDelete_RemovesAppTasks 确认删应用时把它的任务一起清掉。
func TestServeAppDelete_RemovesAppTasks(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "bye", `{"id":"bye","name":"Bye","kind":"frontend"}`)

	db, err := testfixtures.InMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})
	// RemoveTask 会去归档执行过的会话，所以通过真实的 AddTask 落一条任务，
	// 而不是手写 INSERT（那条路没有 scheduler，删的时候也就没有 cron 条目可摘）。
	prevSched := service.GlobalScheduler
	service.GlobalScheduler = service.NewScheduler()
	t.Cleanup(func() {
		service.GlobalScheduler.Stop()
		service.GlobalScheduler = prevSched
	})
	task := &model.ScheduledTask{
		ProjectPath: "/nonexistent-project", Name: "left-behind", CronExpr: "0 * * * *",
		AgentID: "", Prompt: "", Script: "true", AppID: "bye", Status: "active", RepeatMode: "unlimited",
	}
	if err := service.GlobalScheduler.AddTask(task); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	_ = db

	w := httptest.NewRecorder()
	ServeAppDelete(w, appReq(t, http.MethodDelete, "/api/apps/bye", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		TasksDeleted int `json:"tasksDeleted"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.TasksDeleted != 1 {
		t.Fatalf("tasksDeleted = %d, want 1", resp.TasksDeleted)
	}
	var left int
	if err := db.QueryRow(`SELECT COUNT(*) FROM scheduled_tasks WHERE app_id = 'bye'`).Scan(&left); err != nil {
		t.Fatalf("count: %v", err)
	}
	if left != 0 {
		t.Fatalf("%d task(s) left behind for a deleted app", left)
	}
}

// assertProcessExits 等一个进程真的退出（/proc 消失或进入僵尸态）。
func assertProcessExits(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return
		}
		if fields := strings.Fields(string(st)); len(fields) > 2 && (fields[2] == "Z" || fields[2] == "X") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("process %d survived", pid)
}

// TestServeAppClientJS 确认客户端脚本是公开的 JS，且带着 request/invoke 协议。
//
// 这段脚本被沙箱页面用 <script src> 加载；如果它需要登录，opaque origin 的页面
// 很可能拿不到 cookie，脚本 401 ⇒ 页面里所有能力静默失效。
func TestServeAppClientJS(t *testing.T) {
	w := httptest.NewRecorder()
	ServeAppClientJS(w, httptest.NewRequest(http.MethodGet, "/clawbench-app-client.js", http.NoBody))

	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("content type %q", ct)
	}
	body := w.Body.String()
	for _, want := range []string{"clawbench", "invoke", "request", "postMessage"} {
		if !strings.Contains(body, want) {
			t.Errorf("client script is missing %q", want)
		}
	}
}

// TestServeAppsList_IncludesIcon 确认图标随列表下发（data URL），前端不用再
// 发一次可能被沙箱拦掉的图片请求。
func TestServeAppsList_IncludesIcon(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "iconed", `{"id":"iconed","name":"Iconed","kind":"frontend","icon":"icon.svg"}`)
	if err := os.WriteFile(filepath.Join(reg.Root(), "iconed", "icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	ServeAppsList(w, appReq(t, http.MethodGet, "/api/apps", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var resp struct {
		Apps []appEntry `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Apps) != 1 {
		t.Fatalf("apps: %d", len(resp.Apps))
	}
	if !strings.HasPrefix(resp.Apps[0].Icon, "data:image/svg+xml;base64,") {
		t.Fatalf("icon not inlined: %q", resp.Apps[0].Icon)
	}
}

// handlerAbsolutePath 返回一个在当前平台上一定算绝对路径的"根外"路径。
func handlerAbsolutePath() string {
	if runtime.GOOS == "windows" {
		return `C:\Windows\win.ini`
	}
	return "/etc/passwd"
}

func notifyFixture(t *testing.T) {
	t.Helper()
	_, reg := setupAppHost(t)
	putApp(t, reg, "notify-app", `{"id":"notify-app","name":"N","kind":"hosted","command":["true"],"capabilities":["notify.write"]}`)
}

// 应用自带的 MCP 服务不在 config.yaml 里，设置页只能从应用列表看到它们。
// 列表只该给出"有哪些、来自哪个应用"所需的最小信息：command/url 可能带
// 凭证，env/headers 更是，绝不能下发。
func TestServeAppsList_ExposesAppMCPWithoutSecrets(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "todo", `{"id":"todo","name":"待办","mcp":[
		{"name":"todo","transport":"stdio","command":"go","args":["run","{{APP_DIR}}/mcp/main.go"],"env":{"API_KEY":"secret-env-value"}},
		{"name":"remote","transport":"http","url":"https://mcp.example.com","headers":{"Authorization":"Bearer secret-header-value"}}
	]}`)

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
	if len(resp.Apps) != 1 || len(resp.Apps[0].MCP) != 2 {
		t.Fatalf("expected two app MCP servers, got %+v", resp.Apps)
	}
	if resp.Apps[0].MCP[0].Name != "todo" || resp.Apps[0].MCP[0].Transport != "stdio" {
		t.Fatalf("unexpected first entry: %+v", resp.Apps[0].MCP[0])
	}
	body := w.Body.String()
	for _, leaked := range []string{"secret-env-value", "secret-header-value", "mcp.example.com", "{{APP_DIR}}"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("list response leaked %q: %s", leaked, body)
		}
	}
}
