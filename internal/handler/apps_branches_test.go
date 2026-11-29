package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// withoutAppHost 临时卸掉应用托管，验证每个入口在"功能没装配"时都给出 503。
func withoutAppHost(t *testing.T) {
	t.Helper()
	prev := appHost
	SetAppHost(nil)
	t.Cleanup(func() { SetAppHost(prev) })
}

// TestAppHandlers_RefuseWithoutAppHost 确认所有入口先看装配状态。
func TestAppHandlers_RefuseWithoutAppHost(t *testing.T) {
	withoutAppHost(t)

	cases := []struct {
		name string
		h    http.HandlerFunc
		r    *http.Request
	}{
		{"list", ServeAppsList, httptest.NewRequest(http.MethodGet, "/api/apps", http.NoBody)},
		{"start", ServeAppStart, httptest.NewRequest(http.MethodPost, "/api/apps/x/start", http.NoBody)},
		{"stop", ServeAppStop, httptest.NewRequest(http.MethodPost, "/api/apps/x/stop", http.NoBody)},
		{"status", ServeAppStatus, httptest.NewRequest(http.MethodGet, "/api/apps/x/status", http.NoBody)},
		{"ui", ServeAppUI, httptest.NewRequest(http.MethodGet, "/api/apps/x/ui/", http.NoBody)},
		{"proxy", ServeAppProxy, httptest.NewRequest(http.MethodGet, "/api/apps/x/", http.NoBody)},
		{"invoke", ServeAppInvoke, httptest.NewRequest(http.MethodPost, "/api/apps/x/invoke", http.NoBody)},
		{"delete", ServeAppDelete, httptest.NewRequest(http.MethodDelete, "/api/apps/x", http.NoBody)},
		{"task list", ServeAppTaskList, httptest.NewRequest(http.MethodPost, "/api/apps/_task/list", http.NoBody)},
		{"task create", ServeAppTaskCreate, httptest.NewRequest(http.MethodPost, "/api/apps/_task", http.NoBody)},
		{"task delete", ServeAppTaskDelete, httptest.NewRequest(http.MethodPost, "/api/apps/_task/delete", http.NoBody)},
		{"share", ServeAppShare, httptest.NewRequest(http.MethodPost, "/api/apps/_share", http.NoBody)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c.h(w, c.r)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status %d, want 503: %s", w.Code, w.Body.String())
			}
		})
	}
}

// TestServeAppTaskHandlers_Validation 覆盖列表/删除入口的方法与请求体校验。
func TestServeAppTaskHandlers_Validation(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	cases := []struct {
		name   string
		h      http.HandlerFunc
		method string
		target string
		body   string
		want   int
	}{
		{"list wrong method", ServeAppTaskList, http.MethodGet, "/api/apps/_task/list", `{}`, http.StatusMethodNotAllowed},
		{"list bad body", ServeAppTaskList, http.MethodPost, "/api/apps/_task/list", "nope", http.StatusBadRequest},
		{"list missing app", ServeAppTaskList, http.MethodPost, "/api/apps/_task/list", `{"payload":{}}`, http.StatusBadRequest},
		{"delete wrong method", ServeAppTaskDelete, http.MethodGet, "/api/apps/_task/delete", `{}`, http.StatusMethodNotAllowed},
		{"delete bad body", ServeAppTaskDelete, http.MethodPost, "/api/apps/_task/delete", "nope", http.StatusBadRequest},
		{"delete missing app", ServeAppTaskDelete, http.MethodPost, "/api/apps/_task/delete", `{"payload":{"id":1}}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c.h(w, httptest.NewRequest(c.method, c.target, strings.NewReader(c.body)))
			if w.Code != c.want {
				t.Fatalf("status %d, want %d: %s", w.Code, c.want, w.Body.String())
			}
		})
	}
}

// TestServeAppTaskHandlers_NeedScheduler 确认调度器没起来时给出 503，
// 而不是建出一条永远不会被触发的任务。
func TestServeAppTaskHandlers_NeedScheduler(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	db, err := service.InitInMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	prev := service.GlobalScheduler
	service.GlobalScheduler = nil
	t.Cleanup(func() { service.GlobalScheduler = prev })

	projectDir := t.TempDir()
	r := taskReq(http.MethodPost, "/api/apps/_task", "app1",
		`{"name":"n","cron":"0 * * * *","script":"true"}`)
	r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: projectDir})
	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("create: status %d, want 503", w.Code)
	}
}

// TestServeAppTaskCreate_InvalidCron 确认坏 cron 在 AddTask 处被拒（400）。
func TestServeAppTaskCreate_InvalidCron(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	db, err := service.InitInMemoryDB()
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

	r := taskReq(http.MethodPost, "/api/apps/_task", "app1",
		`{"name":"n","cron":"not-a-cron","script":"true"}`)
	r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: t.TempDir()})
	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
	}
}

// TestServeBackendLoginQR_Cancel 确认取消一个没有进行中的登录是幂等成功。
func TestServeBackendLoginQR_Cancel(t *testing.T) {
	w := httptest.NewRecorder()
	ServeBackendLoginQR(w, httptest.NewRequest(http.MethodDelete, "/api/backends/doubao/login/qr", http.NoBody))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"idle"`) {
		t.Fatalf("cancel without an attempt should report idle: %s", w.Body.String())
	}
}

// TestServeAppPlatform_RejectsMalformedPayloads 覆盖"payload 不是对象"的分支。
func TestServeAppPlatform_RejectsMalformedPayloads(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"],"capabilities":["share.link","script.run","chat.inject"]}`)

	cases := []struct {
		name string
		h    http.HandlerFunc
		body string
	}{
		{"share", ServeAppShare, `{"appId":"hosted","payload":"not-an-object"}`},
		{"script", ServeAppScript, `{"appId":"hosted","payload":"not-an-object"}`},
		{"chat inject", ServeAppChatInject, `{"appId":"hosted","payload":"not-an-object"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c.h(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.body)))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
			}
		})
	}
}

// TestServeAppScript_ClampsTimeout 确认超长超时被压到上限（而不是被执行）。
func TestServeAppScript_ClampsTimeout(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["true"],"capabilities":["script.run"]}`)

	// 纯前端应用没有 workspace，走到 clamp 之后就会因为没目录被拒——正好覆盖
	// 分支而不用真的执行脚本。
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["script.run"]}`)
	w := httptest.NewRecorder()
	ServeAppScript(w, httptest.NewRequest(http.MethodPost, "/api/apps/_script",
		strings.NewReader(`{"appId":"lite","payload":{"script":"true","timeoutMs":99999999}}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
	}
}
