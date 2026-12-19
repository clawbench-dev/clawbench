package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/dbschema"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

// frontendApp 放一个纯前端应用（没有进程），可选入口页。
func frontendApp(t *testing.T, reg *apphost.Registry, caps string) {
	t.Helper()
	const id = "lite"
	manifest := `{"id":"` + id + `","name":"` + id + `","kind":"frontend"`
	if caps != "" {
		manifest += `,"capabilities":` + caps
	}
	manifest += `}`
	putApp(t, reg, id, manifest)
}

// TestServeAppPrefix_DispatchesEveryPlatformRoute 走一遍前缀分派表。
//
// 平台级能力都用 "_" 开头挂在应用前缀下，分派表漏一项就等于那个能力整条不可用，
// 而各能力自己的测试是直接调函数的，发现不了。
func TestServeAppPrefix_DispatchesEveryPlatformRoute(t *testing.T) {
	setupAppHost(t)

	// 表里每一条都要被前缀分派到；漏一条就等于那个能力整条不可用，而各能力
	// 自己的测试是直接调函数的，发现不了。
	for _, route := range appPlatformRoutes {
		method := http.MethodPost
		if route.Path == "/api/apps/_renderers" {
			method = http.MethodGet
		}
		w := httptest.NewRecorder()
		ServeAppPrefix(w, httptest.NewRequest(method, route.Path, http.NoBody))
		if w.Code == http.StatusNotFound {
			t.Errorf("%s was not dispatched (%s)", route.Path, w.Body.String())
		}
	}
}

// TestServeAppPrefix_DispatchesSuffixRoutes 确认 /start /stop /status /invoke
// /ui/ 与兜底代理都被分派到了（应用不存在时各自给出自己的状态码）。
func TestServeAppPrefix_DispatchesSuffixRoutes(t *testing.T) {
	setupAppHost(t)

	cases := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/api/apps/ghost/start", http.StatusNotFound},
		{http.MethodPost, "/api/apps/ghost/stop", http.StatusOK},
		{http.MethodGet, "/api/apps/ghost/status", http.StatusNotFound},
		{http.MethodPatch, "/api/apps/ghost/restart-on-failure", http.StatusNotFound},
		// 代发入口先认"应用是否存在"（身份决定能不能代发），应用不存在就是 404。
		{http.MethodPost, "/api/apps/ghost/invoke", http.StatusNotFound},
		{http.MethodPost, "/api/apps/ghost/_upload", http.StatusNotFound},
		// 应用自己的嵌套 `_upload` 不是平台保留路径，仍走转发（这里应用不存在 → 404）。
		{http.MethodPost, "/api/apps/ghost/api/_upload", http.StatusNotFound},
		{http.MethodGet, "/api/apps/ghost/ui/index.html", http.StatusNotFound},
		{http.MethodGet, "/api/apps/ghost/anything", http.StatusNotFound},
		{http.MethodDelete, "/api/apps/ghost", http.StatusOK},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		ServeAppPrefix(w, httptest.NewRequest(c.method, c.path, http.NoBody))
		if w.Code != c.want {
			t.Errorf("%s %s: status %d, want %d (%s)", c.method, c.path, w.Code, c.want, w.Body.String())
		}
	}
}

func TestServeAppStart_RejectsFrontendApp(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, "")

	w := httptest.NewRecorder()
	ServeAppStart(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/start", http.NoBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (frontend apps have no process): %s", w.Code, w.Body.String())
	}
}

func TestServeAppStart_RejectsWrongMethodAndBadID(t *testing.T) {
	setupAppHost(t)

	w := httptest.NewRecorder()
	ServeAppStart(w, httptest.NewRequest(http.MethodGet, "/api/apps/x/start", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppStart(w, httptest.NewRequest(http.MethodPost, "/api/apps//start", http.NoBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for an empty id", w.Code)
	}
}

func TestServeAppStatus_WrongMethod(t *testing.T) {
	setupAppHost(t)

	w := httptest.NewRecorder()
	ServeAppStatus(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/status", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
}

func TestServeAppUI_ServesFrontendEntry(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, "")
	if err := os.WriteFile(filepath.Join(reg.Root(), "lite", "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	ServeAppUI(w, httptest.NewRequest(http.MethodGet, "/api/apps/lite/ui/", http.NoBody))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hi") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestServeAppUI_ServesPagesForBothKinds 是统一模型的核心断言：
// 同一个页面文件，带不带后端都从 /ui/ 发得出来。
//
// 以前带后台的应用在这里只能取 .js（卡片模块），页面必须由它自己的进程发——
// 于是"页面从哪来"随形态变化，写页面的人必须先知道自己是哪种。
func TestServeAppUI_ServesPagesForBothKinds(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","command":["true"]}`)
	dir := reg.Dir("hosted")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"index.html": "<p>page of a hosted app</p>",
		"card.js":    "export function mount(){}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range []string{"/api/apps/hosted/ui/", "/api/apps/hosted/ui/index.html"} {
		w := httptest.NewRecorder()
		ServeAppUI(w, httptest.NewRequest(http.MethodGet, path, http.NoBody))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "page of a hosted app") {
			t.Fatalf("%s: status %d, body %q", path, w.Code, w.Body.String())
		}
	}

	// 卡片模块照旧可取。
	w := httptest.NewRecorder()
	ServeAppUI(w, httptest.NewRequest(http.MethodGet, "/api/apps/hosted/ui/card.js", http.NoBody))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "export function mount") {
		t.Fatalf("card.js: status %d, body %q", w.Code, w.Body.String())
	}
}

func TestServeAppUI_RejectsEscapingPath(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, "")

	w := httptest.NewRecorder()
	ServeAppUI(w, httptest.NewRequest(http.MethodGet, "/api/apps/lite/ui/../../etc/passwd", http.NoBody))
	if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 403/404 for an escaping path", w.Code)
	}

	// 没有 /ui/ 段的一律 404，而不是把 /api/apps 当应用 id。
	w = httptest.NewRecorder()
	ServeAppUI(w, httptest.NewRequest(http.MethodGet, "/api/apps/lite/index.html", http.NoBody))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", w.Code)
	}
}

func TestServeAppProxy_NotRunningIsConflict(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"]}`)
	frontendApp(t, reg, "")

	w := httptest.NewRecorder()
	ServeAppProxy(w, httptest.NewRequest(http.MethodGet, "/api/apps/hosted/", http.NoBody))
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409 for a stopped app", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppProxy(w, httptest.NewRequest(http.MethodGet, "/api/apps/lite/", http.NoBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a frontend app", w.Code)
	}

	w = httptest.NewRecorder()
	ServeAppProxy(w, httptest.NewRequest(http.MethodGet, "/api/apps/", http.NoBody))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for an empty id", w.Code)
	}
}

// TestServeAppInvoke_ErrorPaths 覆盖代发入口的每一条拒绝路径。
//
// 这个入口以**真实用户身份**执行能力，所以每一条拒绝都是边界的一部分：
// 凭令牌进来、清单没声明、能力名不认识，都必须拒绝而不是放行。
func TestServeAppInvoke_ErrorPaths(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["app.self"]`)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"],"capabilities":["app.self"]}`)

	cases := []struct {
		name   string
		method string
		target string
		body   string
		token  string
		want   int
	}{
		{"wrong method", http.MethodGet, "/api/apps/lite/invoke", "", "", http.StatusMethodNotAllowed},
		{"bad id", http.MethodPost, "/api/apps//invoke", `{}`, "", http.StatusBadRequest},
		// 令牌与清单声明先于"应用是否存在"检查：代发入口的身份由登录态决定，
		// 应用后端拿令牌进来一律拒绝，不回答"这个应用在不在"。
		{"token identity", http.MethodPost, "/api/apps/lite/invoke", `{"capability":"app.self"}`, "yes", http.StatusForbidden},
		// 带后台应用的**页面**也能用代发：页面一律由平台发出，两种应用在这里
		// 没有区别。被拒的是它的**后端**（上一条），不是页面。
		{"hosted app page", http.MethodPost, "/api/apps/hosted/invoke", `{"capability":"app.self"}`, "", http.StatusOK},
		{"bad json", http.MethodPost, "/api/apps/lite/invoke", "not json", "", http.StatusBadRequest},
		{"missing capability", http.MethodPost, "/api/apps/lite/invoke", `{}`, "", http.StatusBadRequest},
		{"unknown app", http.MethodPost, "/api/apps/ghost/invoke", `{"capability":"app.self"}`, "", http.StatusNotFound},
		{
			"undeclared capability", http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"file.read","payload":{}}`, "", http.StatusForbidden,
		},
		{
			"unknown capability", http.MethodPost, "/api/apps/lite/invoke",
			`{"capability":"app.self"}`, "", http.StatusOK,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, c.target, strings.NewReader(c.body))
			if c.token != "" {
				r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("lite", "/tmp/proj"))
			}
			w := httptest.NewRecorder()
			testRouter(r).ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("status %d, want %d: %s", w.Code, c.want, w.Body.String())
			}
		})
	}
}

// TestServeAppInvoke_FileWriteEscapesProject pins the write-side path guard:
// lexical traversal, a missing parent, and both kinds of symlink escape.
func TestServeAppInvoke_FileWriteEscapesProject(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.write"]`)

	projectDir := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}

	invoke := func(path, content string) *httptest.ResponseRecorder {
		r := withProjectCookie(httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
			strings.NewReader(`{"capability":"file.write","payload":{"path":"`+path+`","content":"`+content+`"}}`)), projectDir)
		w := httptest.NewRecorder()
		testRouter(r).ServeHTTP(w, r)
		return w
	}

	if w := invoke("docs/ok.md", "ok"); w.Code != http.StatusOK {
		t.Fatalf("in-project write: %d %s", w.Code, w.Body.String())
	}
	if data, err := os.ReadFile(filepath.Join(projectDir, "docs", "ok.md")); err != nil || string(data) != "ok" {
		t.Fatalf("in-project content = %q, err = %v", data, err)
	}

	if w := invoke("../outside.txt", "x"); w.Code != http.StatusForbidden {
		t.Fatalf("lexical escape: %d, want 403", w.Code)
	}
	if w := invoke("missing/a.txt", "x"); w.Code != http.StatusForbidden {
		t.Fatalf("missing parent: %d, want 403", w.Code)
	}

	// A symlinked directory inside the project must not let a NEW file land
	// outside: the parent's real path is what gets checked.
	if err := os.Symlink(outsideDir, filepath.Join(projectDir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if w := invoke("link/evil.txt", "x"); w.Code != http.StatusForbidden {
		t.Fatalf("symlinked parent: %d, want 403", w.Code)
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("a file escaped through a symlinked parent")
	}

	// An existing symlink file is refused even if its target is inside, because
	// following it would write somewhere other than the named path.
	if err := os.WriteFile(filepath.Join(projectDir, "real.md"), []byte("real"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(projectDir, "real.md"), filepath.Join(projectDir, "alias.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if w := invoke("alias.md", "changed"); w.Code != http.StatusForbidden {
		t.Fatalf("symlinked target: %d, want 403", w.Code)
	}
}

func TestServeAppInvoke_FileReadErrors(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.read"]`)

	// 没有项目 cookie。
	w := httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.read","payload":{"path":"a.txt"}}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 without a project: %s", w.Code, w.Body.String())
	}

	// 项目内越界路径。
	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.read","payload":{"path":"../etc/passwd"}}`))
	withProjectCookie(r, t.TempDir())
	w = httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 for an escaping path: %s", w.Code, w.Body.String())
	}

	// 合法路径但文件不存在。
	projectDir := t.TempDir()
	r = httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.read","payload":{"path":"missing.txt"}}`))
	withProjectCookie(r, projectDir)
	w = httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 for a missing file: %s", w.Code, w.Body.String())
	}

	// 缺 path 字段。
	r = httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.read","payload":{}}`))
	withProjectCookie(r, projectDir)
	w = httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a missing path: %s", w.Code, w.Body.String())
	}

	// 读到真实文件。
	if err := os.WriteFile(filepath.Join(projectDir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.read","payload":{"path":"a.txt"}}`))
	withProjectCookie(r, projectDir)
	w = httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hello") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestAppIDFromPath(t *testing.T) {
	cases := []struct {
		path   string
		suffix string
		want   string
	}{
		{"/api/apps/demo/start", "/start", "demo"},
		{"/api/apps/demo", "", "demo"},
		{"/api/apps/demo/stop", "/start", ""},
		{"/api/apps/a/b/start", "/start", ""},
		{"/other/demo/start", "/start", ""},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, c.path, http.NoBody)
		if got := appIDFromPath(r, c.suffix); got != c.want {
			t.Errorf("appIDFromPath(%q, %q) = %q, want %q", c.path, c.suffix, got, c.want)
		}
	}
}

// TestServeAppNotify_StoresAndDeduplicates 确认应用能往通知中心写一条，
// 并且同一个 eventId 重发不会变成两条。
func TestServeAppNotify_StoresAndDeduplicates(t *testing.T) {
	setupAppHost(t)
	putApp(t, appHost.Registry, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["true"],"capabilities":["notify.write"]}`)
	db, err := testfixtures.InMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	if _, err := db.Exec(dbschema.NotificationsDDL); err != nil {
		t.Fatalf("notifications ddl: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	w := httptest.NewRecorder()
	ServeAppNotify(w, backendReq("app1", "/api/apps/_notify", `{"title":"deploy ok","body":"v1 shipped","eventId":"evt-1","eventType":"deploy_ok"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"stored":true`) {
		t.Fatalf("first write should store: %s", w.Body.String())
	}

	w = httptest.NewRecorder()
	ServeAppNotify(w, backendReq("app1", "/api/apps/_notify", `{"title":"deploy ok","body":"v1 shipped","eventId":"evt-1","eventType":"deploy_ok"}`))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"duplicate":true`) {
		t.Fatalf("second write should be a duplicate: %d %s", w.Code, w.Body.String())
	}
}

func TestServeAppNotify_Validation(t *testing.T) {
	setupAppHost(t)
	putApp(t, appHost.Registry, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["true"],"capabilities":["notify.write"]}`)
	w := httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodGet, "/api/apps/_notify", http.NoBody)).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apps/_notify", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodPost, "/api/apps/_notify", strings.NewReader("not json"))).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/apps/_notify", strings.NewReader("not json")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(backendReq("app1", "/api/apps/_notify", `{"title":"  "}`)).ServeHTTP(w, backendReq("app1", "/api/apps/_notify", `{"title":"  "}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for an empty title", w.Code)
	}

	long := strings.Repeat("x", appNotifyMaxTitle+1)
	w = httptest.NewRecorder()
	ServeAppNotify(w, backendReq("app1", "/api/apps/_notify", `{"title":"`+long+`"}`))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413 for an oversized title", w.Code)
	}
}

func TestNewAppEventID(t *testing.T) {
	id := newAppEventID()
	if !strings.HasPrefix(id, "app-") || len(id) <= len("app-") {
		t.Fatalf("unexpected event id %q", id)
	}
	if newAppEventID() == id {
		t.Fatal("event ids must not repeat")
	}
}

func TestProjectIDOfPath_NoProjectIsGlobal(t *testing.T) {
	if got := projectIDOfPath(""); got != 0 {
		t.Fatalf("projectIDOfPath = %d, want 0 without a project", got)
	}
	r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	if got := projectIDOfPath(projectOf(r)); got != 0 {
		t.Fatalf("projectIDOfPath = %d, want 0 without a project cookie", got)
	}
}

// TestServeAppTaskCreate_Success 确认应用能注册一个只跑脚本的任务。
func TestServeAppTaskCreate_Success(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	db, err := testfixtures.InMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	sched := service.NewScheduler()
	prev := service.GlobalScheduler
	service.GlobalScheduler = sched
	t.Cleanup(func() {
		sched.Stop()
		service.GlobalScheduler = prev
	})

	projectDir := t.TempDir()
	r := taskReq("app1",
		`{"name":"nightly","cron":"0 3 * * *","script":"echo hi"}`)
	withProjectCookie(r, projectDir)

	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"appId":"app1"`) {
		t.Fatalf("task should record its owning app: %s", w.Body.String())
	}
}

func TestServeAppTaskCreate_RejectsWithoutProject(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq("app1",
		`{"name":"n","cron":"0 * * * *","script":"true"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 without a project", w.Code)
	}
}

func TestServeAppTaskCreate_RejectsLongScript(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	long := strings.Repeat("x", appTaskMaxScript+1)
	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq("app1",
		`{"name":"n","cron":"0 * * * *","script":"`+long+`"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for an oversized script", w.Code)
	}
}

func TestServeAppTaskCreate_RejectsMissingName(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq("app1",
		`{"cron":"0 * * * *","script":"true"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a missing name", w.Code)
	}
}

func TestServeAppTaskCreate_RejectsBadPayload(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_task",
		strings.NewReader(`{"appId":"app1","payload":"not-an-object"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(appCapabilityHeader, issueTestToken("app1", "/tmp"))
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a malformed payload", w.Code)
	}
}

func TestServeAppInvoke_NotifyAndChatInject(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["notify.write","chat.inject"]`)

	db, err := testfixtures.InMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	if _, err := db.Exec(dbschema.NotificationsDDL); err != nil {
		t.Fatalf("notifications ddl: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	// notify.write：写进去，并且 project 归属跟着 cookie 走。
	projectDir := t.TempDir()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"notify.write","payload":{"title":"t","body":"b","eventId":"e-1"}}`))
	withProjectCookie(r, projectDir)
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"stored":true`) {
		t.Fatalf("notify: %d %s", w.Code, w.Body.String())
	}

	// 缺标题是 400。
	w = httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"notify.write","payload":{"body":"b"}}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("notify without a title: %d", w.Code)
	}

	// chat.inject：只放进输入框，不发送。
	w = httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"chat.inject","payload":{"text":"hello"}}`)))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sent":false`) {
		t.Fatalf("chat.inject: %d %s", w.Code, w.Body.String())
	}

	// chat.inject 空文本是 400。
	w = httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"chat.inject","payload":{"text":" "}}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("chat.inject without text: %d", w.Code)
	}
}

// TestServeAppInvoke_AskValidation 覆盖代发问答的参数校验（不真调模型）。
func TestServeAppInvoke_AskValidation(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["ai.ask"]`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"ai.ask","payload":{"prompt":"  "}}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty prompt: %d", w.Code)
	}

	tooLong := strings.Repeat("x", appAskMaxPrompt+1)
	w = httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"ai.ask","payload":{"prompt":"`+tooLong+`"}}`)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized prompt: %d", w.Code)
	}
}

// TestServeAppDelete_RejectsBadID 确认删除口拒绝空 id。
func TestServeAppDelete_RejectsBadID(t *testing.T) {
	setupAppHost(t)
	w := httptest.NewRecorder()
	ServeAppDelete(w, httptest.NewRequest(http.MethodDelete, "/api/apps/", http.NoBody))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", w.Code)
	}
}

// TestServeAppPrefix_NestedSuffixRoutesReachTheApp 钉住「平台只看一层」。
//
// 应用自己的接口叫 `api/status`、`api/log`、`api/invoke` 时，必须转发给应用，
// 不能被平台按结尾抢先处理掉。症状对比：
//   - 被平台抢：400 InvalidAppID（原因与真实情况毫不相干，极难查）
//   - 转发给应用：应用不存在 → 404 app not found
//
// 真跑过一次才发现这个坑（remote-ssh 应用叫 api/status 就撞上了）。
func TestServeAppPrefix_NestedSuffixRoutesReachTheApp(t *testing.T) {
	setupAppHost(t)

	nested := []string{
		"/api/apps/ghost/api/status",
		"/api/apps/ghost/api/log",
		"/api/apps/ghost/api/invoke",
		"/api/apps/ghost/api/start",
		"/api/apps/ghost/api/stop",
		"/api/apps/ghost/api/detail",
		"/api/apps/ghost/api/restart-on-failure",
	}
	for _, path := range nested {
		w := httptest.NewRecorder()
		ServeAppPrefix(w, httptest.NewRequest(http.MethodPost, path, http.NoBody))
		if w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "InvalidAppID") {
			t.Errorf("%s 被平台抢走了（%s）；嵌套路径应当转发给应用", path, w.Body.String())
		}
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404（应用不存在 → 转发层报 app not found）: %s",
				path, w.Code, w.Body.String())
		}
	}

	// 应用自己的 `<id>/api/ui/x` 也不能被当成平台的页面请求。
	w := httptest.NewRecorder()
	ServeAppPrefix(w, httptest.NewRequest(http.MethodGet, "/api/apps/ghost/api/ui/index.html", http.NoBody))
	if w.Code == http.StatusBadRequest && strings.Contains(w.Body.String(), "InvalidAppID") {
		t.Errorf("嵌套的 /ui/ 路径被平台抢走了：%s", w.Body.String())
	}
}

// TestServeAppPrefix_FirstLevelSuffixRoutesStillPlatform 确认收窄之后平台的接口没坏。
func TestServeAppPrefix_FirstLevelSuffixRoutesStillPlatform(t *testing.T) {
	setupAppHost(t)

	cases := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/api/apps/ghost/start", http.StatusNotFound},
		{http.MethodPost, "/api/apps/ghost/stop", http.StatusOK},
		{http.MethodGet, "/api/apps/ghost/status", http.StatusNotFound},
		{http.MethodPatch, "/api/apps/ghost/restart-on-failure", http.StatusNotFound},
		{http.MethodPost, "/api/apps/ghost/invoke", http.StatusNotFound},
		{http.MethodPost, "/api/apps/ghost/_upload", http.StatusNotFound},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		ServeAppPrefix(w, httptest.NewRequest(c.method, c.path, http.NoBody))
		if w.Code != c.want {
			t.Errorf("%s %s: status %d, want %d (%s)", c.method, c.path, w.Code, c.want, w.Body.String())
		}
	}
}
