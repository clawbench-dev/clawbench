package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
)

// putTaskApp 放一个声明了 task.write 的应用。
func putTaskApp(t *testing.T, reg *apphost.Registry, id string, withCap bool) {
	t.Helper()
	caps := ""
	if withCap {
		caps = `,"capabilities":["task.write"]`
	}
	putApp(t, reg, id, `{"id":"`+id+`","name":"`+id+`","kind":"hosted","command":["true"]`+caps+`}`)
}

// taskReq 构造一个平台能力请求。
func taskReq(method, url, appID, payload string) *http.Request {
	body := `{"appId":"` + appID + `","payload":` + payload + `}`
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(appCapabilityHeader, issueTestToken(appID, "/tmp"))
	return r
}

// projectCookie 让请求带上当前项目。
func projectCookie(r *http.Request, project string) *http.Request {
	r.AddCookie(&http.Cookie{Name: model.ScopedCookieName("clawbench_project"), Value: url.QueryEscape(project)})
	return r
}

// TestServeAppTaskCreate_RequiresCapability 确认清单里没声明就建不了。
func TestServeAppTaskCreate_RequiresCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "bare", false)

	w := httptest.NewRecorder()
	r := projectCookie(taskReq(http.MethodPost, "/api/apps/_task", "bare",
		`{"name":"n","cron":"0 * * * *","script":"echo hi"}`), t.TempDir())
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), apphost.CapabilityTaskWrite) {
		t.Fatalf("error should name the missing capability: %s", w.Body.String())
	}
}

func TestServeAppTaskCreate_Validation(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)
	proj := t.TempDir()

	cases := []struct {
		name string
		body string
		want int
	}{
		{"empty script", `{"name":"n","cron":"0 * * * *"}`, http.StatusBadRequest},
		{"missing cron", `{"name":"n","script":"echo hi"}`, http.StatusBadRequest},
		{"missing name", `{"cron":"0 * * * *","script":"echo hi"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		testRouter(projectCookie(taskReq(http.MethodPost, "/api/apps/_task", "app1", tc.body), proj)).ServeHTTP(w, projectCookie(taskReq(http.MethodPost, "/api/apps/_task", "app1", tc.body), proj))
		if w.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d: %s", tc.name, w.Code, tc.want, w.Body.String())
		}
	}

	w := httptest.NewRecorder()
	testRouter(taskReq(http.MethodPost, "/api/apps/_task", "ghost", `{"name":"n"}`)).ServeHTTP(w, taskReq(http.MethodPost, "/api/apps/_task", "ghost", `{"name":"n"}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown app: status = %d, want 404", w.Code)
	}

	w = httptest.NewRecorder()
	testRouter(httptest.NewRequest(http.MethodGet, "/api/apps/_task", http.NoBody)).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/apps/_task", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: status = %d, want 405", w.Code)
	}

	// 有脚本、有 cron、有项目，但没装配调度器：明确 503，不假装成功。
	w = httptest.NewRecorder()
	ServeAppTaskCreate(w, projectCookie(taskReq(http.MethodPost, "/api/apps/_task", "app1",
		`{"name":"n","cron":"0 * * * *","script":"echo hi"}`), proj))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no scheduler: status = %d, want 503: %s", w.Code, w.Body.String())
	}
}

// TestServeInvokeTaskWrite_FrontendHasNoWorkspace 确认纯前端应用的代发被明确拒绝。
func TestServeInvokeTaskWrite_FrontendHasNoWorkspace(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["task.write"]}`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"task.write","payload":{}}`))
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "nowhere to run") {
		t.Fatalf("error should explain why: %s", w.Body.String())
	}
}
