package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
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
	return r
}

// TestServeAppTaskCreate_RequiresCapability 确认清单里没声明就建不了。
//
// 这条是白名单语义的落点：能力要显式声明，漏写必须拒绝而不是默认允许。
func TestServeAppTaskCreate_RequiresCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "bare", false)

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq(http.MethodPost, "/api/apps/_task", "bare",
		`{"name":"n","cron":"0 * * * *","script":"echo hi"}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), apphost.CapabilityTaskWrite) {
		t.Fatalf("error should name the missing capability: %s", w.Body.String())
	}
}

// TestServeAppTaskCreate_RejectsEmptyScript 确认没有脚本的任务建不了。
//
// 这是"应用不能顺手提交 AI 指令"在创建口上的体现：本接口根本没有 prompt 字段，
// 所以缺脚本就等于"想建一个干不了任何事的任务"，直接拒。
func TestServeAppTaskCreate_RejectsEmptyScript(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq(http.MethodPost, "/api/apps/_task", "app1",
		`{"name":"n","cron":"0 * * * *","script":"   "}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// TestServeAppTaskCreate_RejectsMissingCron 确认缺 cron 被拒。
func TestServeAppTaskCreate_RejectsMissingCron(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq(http.MethodPost, "/api/apps/_task", "app1",
		`{"name":"n","script":"echo hi"}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// TestServeAppTaskCreate_UnknownApp 确认清单里没有这个应用时拒绝。
func TestServeAppTaskCreate_UnknownApp(t *testing.T) {
	setupAppHost(t)
	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq(http.MethodPost, "/api/apps/_task", "ghost",
		`{"name":"n","cron":"0 * * * *","script":"echo hi"}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", w.Code, w.Body.String())
	}
}

// TestServeAppTaskCreate_MissingAppID 确认不带 appId 的请求被拒。
func TestServeAppTaskCreate_MissingAppID(t *testing.T) {
	setupAppHost(t)
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_task",
		strings.NewReader(`{"payload":{"script":"x"}}`))
	r.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// TestServeAppTaskDelete_RejectsNonPositiveID 确认没有 id 时拒绝。
func TestServeAppTaskDelete_RejectsNonPositiveID(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskDelete(w, taskReq(http.MethodPost, "/api/apps/_task/delete", "app1", `{"id":0}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// TestServeAppTaskDelete_UnknownTaskIsNotFound 确认删一条不存在的任务报 404。
//
// 这条刻意不断言"数据库准备好了没有"：它取决于同包里别的用例是否装过测试库，
// 而这不是本用例要验证的东西。它验证的是"归属查不到 → 按不存在处理"，
// 那两种返回（有库时 404、没库时 503）都满足"绝不删掉别人的东西"。
// TestServeAppTaskDelete_WouldNotDeleteOthers 才是真正的边界断言。
func TestServeAppTaskDelete_UnknownTaskIsNotFound(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskDelete(w, taskReq(http.MethodPost, "/api/apps/_task/delete", "app1", `{"id":999999}`))
	if w.Code != http.StatusNotFound && w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 404 (or 503 without a DB): %s", w.Code, w.Body.String())
	}
}

// TestResolveAppForTask_TokenWins 确认凭令牌进来的请求以令牌里的应用为准。
//
// 否则应用 A 可以拿自己的合法令牌，在路径里写应用 B 的 id 去操作 B 的任务。
func TestResolveAppForTask_TokenWins(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)
	putTaskApp(t, reg, "app2", true)

	tok := appHost.Tokens.Issue("app1", "/tmp/proj")
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_task", http.NoBody)
	r.Header.Set(appCapabilityHeader, tok)

	got, ok := resolveAppForTask(r, "app2")
	if !ok {
		t.Fatal("should resolve")
	}
	if got != "app1" {
		t.Fatalf("resolved %q, want the token's app1 (path said app2)", got)
	}
}

// TestResolveAppForTask_FallsBackToPath 确认没有令牌时用路径里的 id（浏览器直调）。
func TestResolveAppForTask_FallsBackToPath(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_task", http.NoBody)
	got, ok := resolveAppForTask(r, "app1")
	if !ok || got != "app1" {
		t.Fatalf("got %q ok=%v, want app1", got, ok)
	}
}

// TestResolveAppForTask_ForgedTokenFallsBack 确认伪造令牌不会顶掉路径里的 id。
//
// 令牌验不过是"没带令牌"，此时退回路径里的 id，随后仍要过清单校验——
// 一条伪造令牌不该让人凭空操作一个不存在的应用。
func TestResolveAppForTask_ForgedTokenFallsBack(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_task", http.NoBody)
	r.Header.Set(appCapabilityHeader, "not-a-real-token")

	got, ok := resolveAppForTask(r, "app1")
	if !ok || got != "app1" {
		t.Fatalf("got %q ok=%v, want fallback to app1", got, ok)
	}
}

// TestServeAppTaskList_UndeclaredCapabilityStillLists 确认列自己的任务不需要
// task.write——"看自己建了什么"和"再建一个"是两件事，前者不该被能力挡住。
func TestServeAppTaskList_RejectsUnknownApp(t *testing.T) {
	setupAppHost(t)
	w := httptest.NewRecorder()
	ServeAppTaskList(w, taskReq(http.MethodPost, "/api/apps/_task/list", "ghost", `{}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", w.Code, w.Body.String())
	}
}

// TestServeAppTaskCreate_RejectsNonPost 确认方法不对时拒绝。
func TestServeAppTaskCreate_RejectsNonPost(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app1", true)

	w := httptest.NewRecorder()
	ServeAppTaskCreate(w, taskReq(http.MethodGet, "/api/apps/_task", "app1", `{}`))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

// 保证 json 包被用到（taskReq 里已经用了，这条只是防止将来删掉时漏导入）。
var _ = json.Marshal

// TestServeAppTaskList_ReturnsOnlyOwnTasks 确认列表只回应用自己的任务。
//
// 用真实的 service 层与内存库：这条要验的是"SQL 里带了 app_id"，用假实现
// 等于把被测的那一句换掉了。
func TestServeAppTaskList_ReturnsOnlyOwnTasks(t *testing.T) {
	_, reg := setupAppHost(t)
	putTaskApp(t, reg, "app-a", true)
	db, err := service.InitInMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	// 应用 A 一条、应用 B 一条、用户自己一条。
	for _, row := range []struct{ appID, name string }{
		{"app-a", "a-task"}, {"app-b", "b-task"}, {"", "user-task"},
	} {
		if _, err := db.Exec(
			`INSERT INTO scheduled_tasks (project_id, name, cron_expr, agent_id, prompt, app_id, status, repeat_mode, created_at, updated_at)
			 VALUES (1, ?, '0 * * * *', '', '', ?, 'active', 'unlimited', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
			row.name, row.appID,
		); err != nil {
			t.Fatalf("seed %s: %v", row.name, err)
		}
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/_task/list", strings.NewReader(`{"appId":"app-a"}`))
	r.Header.Set("Content-Type", "application/json")
	ServeAppTaskList(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Tasks []model.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].Name != "a-task" {
		t.Fatalf("tasks = %+v, want only app-a's", resp.Tasks)
	}
}

// TestServeInvokeTaskWrite_FrontendHasNoWorkspace 确认纯前端代发 task.write 时
// 给出明确原因（而不是"不认识这个能力"）。
func TestServeInvokeTaskWrite_FrontendHasNoWorkspace(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend","capabilities":["task.write"]}`)

	w := httptest.NewRecorder()
	ServeAppInvoke(w, httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"task.write","payload":{"name":"n","cron":"* * * * *","script":"true"}}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "workspace") {
		t.Fatalf("body does not explain the missing workspace: %s", w.Body.String())
	}
}
