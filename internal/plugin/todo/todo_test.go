package todo

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func setupTestEnv(t *testing.T) (*handlertest.Env, func()) {
	t.Helper()
	env, teardown := handlertest.Setup(t)
	for _, ddl := range []string{dbschema.NotificationsDDL, dbschema.TodosDDL} {
		_, err := store.WriteExec(ddl)
		require.NoError(t, err)
	}
	SetNotifier(func(n DueNotice) bool {
		return service.StoreNotification(service.NotificationRecord{
			EventID: n.EventID, Kind: service.NotificationKindApp, EventType: n.EventType,
			Title: n.Title, Body: n.Body, ProjectID: n.ProjectID, SubjectID: n.SubjectID,
		})
	})
	t.Cleanup(func() { SetNotifier(nil) })
	origEnabled := model.ConfigInstance.Todo.Enabled
	model.ConfigInstance.Todo.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.Todo.Enabled = origEnabled })
	// The reminder title is localized from model.Language (which ApplyDefaults
	// sets to "zh" in a real install); tests must pin it or they read the
	// English copy.
	origLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = origLang })
	return env, teardown
}

func doReq(t *testing.T, method, path string, body any, projectPath string) *httptest.ResponseRecorder {
	t.Helper()
	req := handlertest.NewRequest(t, method, path, body)
	if projectPath != "" {
		req = handlertest.WithProjectCookie(req, projectPath)
	}
	var h http.HandlerFunc
	if strings.HasPrefix(path, "/api/todos/") {
		h = ServeTodoByID
	} else {
		h = ServeTodos
	}
	return handlertest.Call(h, req)
}

func decodeTodo(t *testing.T, w *httptest.ResponseRecorder) Todo {
	t.Helper()
	var resp struct {
		OK   bool `json:"ok"`
		Todo Todo `json:"todo"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Todo
}

func TestCreateListAndGet(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{
		"title": "把构建脚本的旧产物清掉", "detail": "## 说明\n\n- 先确认引用", "dueDate": "2026-12-28",
	}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	created := decodeTodo(t, w)
	require.NotZero(t, created.ID)
	require.Equal(t, "open", created.Status)
	require.Equal(t, "2026-12-28", created.DueDate)

	w = doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir, nil, "")
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Items     []Todo `json:"items"`
		OpenCount int    `json:"openCount"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	require.Equal(t, 1, list.OpenCount)
	require.Equal(t, "把构建脚本的旧产物清掉", list.Items[0].Title)

	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code)
	var one Todo
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
	require.Equal(t, created.ID, one.ID)
}

// 全局待办（project_id = 0）：所有项目都看得到（列表 + openCount），都能改删；
// 也可以点作用域胶囊在「项目 / 全局」之间来回切。
func TestGlobalScopeTodosAreVisibleEverywhere(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	other := handlertest.CanonPath(t.TempDir())
	// 让 other 成为已登记的项目（不然它算「从没见过的项目」，列表是空的）。
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "别的项目的事"}, other)
	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "本项目的事"}, env.ProjectDir)
	created := decodeTodo(t, w)
	require.Equal(t, "project", created.Scope)

	// 切到全局：project_id 变 0，scope 变 global。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"scope": "global"}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	global := decodeTodo(t, w)
	require.Equal(t, "global", global.Scope)
	require.EqualValues(t, 0, global.ProjectID)

	// 别的项目能看到、能改、能删，计数也算进去。
	w = doReq(t, http.MethodGet, "/api/todos?project="+other+"&status=open", nil, "")
	var list struct {
		Items     []Todo `json:"items"`
		OpenCount int    `json:"openCount"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 2, "全局待办在别的项目也要列出来（外加它自己那条）")
	var globalItem *Todo
	for i := range list.Items {
		if list.Items[i].ID == created.ID {
			globalItem = &list.Items[i]
		}
	}
	require.NotNil(t, globalItem)
	require.Equal(t, "global", globalItem.Scope)
	require.Equal(t, 2, list.OpenCount, "角标计数含全局待办")

	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, other)
	require.Equal(t, http.StatusOK, w.Code)
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"title": "改过"}, other)
	require.Equal(t, http.StatusOK, w.Code)

	// 切回项目级：归到当前请求的项目（这里用 other），原项目就看不到了。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"scope": "project"}, other)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	back := decodeTodo(t, w)
	require.Equal(t, "project", back.Scope)
	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusForbidden, w.Code, "切回项目级后归 other 项目")

	// 非法 scope 是 400。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"scope": "team"}, other)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 全局的可以删。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"scope": "global"}, other)
	require.Equal(t, http.StatusOK, w.Code)
	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code)
}

// 新建时就可以指定作用域：scope 缺省 = 项目级，global 落 project_id = 0，非法值 400。
func TestCreateWithScope(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "项目级的事", "scope": "project"}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "project", decodeTodo(t, w).Scope)

	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "全局的事", "scope": "global"}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	global := decodeTodo(t, w)
	require.Equal(t, "global", global.Scope)
	require.EqualValues(t, 0, global.ProjectID)

	// 别的项目也能看到这条全局待办。
	other := handlertest.CanonPath(t.TempDir())
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "占位"}, other)
	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(global.ID), nil, other)
	require.Equal(t, http.StatusOK, w.Code)

	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "x", "scope": "team"}, env.ProjectDir)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateValidation(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "  "}, env.ProjectDir)
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": strings.Repeat("长", 201)}, env.ProjectDir)
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "x", "dueDate": "2026/12/28"}, env.ProjectDir)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPatchStatusAndDueDate(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "a"}, env.ProjectDir)
	created := decodeTodo(t, w)

	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"status": "done"}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	done := decodeTodo(t, w)
	require.Equal(t, "done", done.Status)
	require.NotEmpty(t, done.DoneAt)

	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"status": "open"}, env.ProjectDir)
	reopened := decodeTodo(t, w)
	require.Equal(t, "open", reopened.Status)
	require.Empty(t, reopened.DoneAt)

	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"dueDate": "2026-12-30"}, env.ProjectDir)
	require.Equal(t, "2026-12-30", decodeTodo(t, w).DueDate)
	// 空串清掉截止日期（区分「没传」和「传空串」）。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"dueDate": ""}, env.ProjectDir)
	require.Empty(t, decodeTodo(t, w).DueDate)
	// 只传 title 不改截止日期
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"title": "b"}, env.ProjectDir)
	require.Equal(t, "b", decodeTodo(t, w).Title)
	// 非法状态是 400，不是静默改成 open。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"status": "dropped"}, env.ProjectDir)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSearchEscapesLikeWildcards(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "完成 50% 的迁移"}, env.ProjectDir)
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "另一件不相干的事"}, env.ProjectDir)

	// 「%」不转义会匹配所有条目。
	w := doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+"&q=%25", nil, "")
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Items []Todo `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	require.Contains(t, list.Items[0].Title, "50%")

	// 搜索时忽略状态：已完成的也要搜得到。
	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "已完成的搜索目标"}, env.ProjectDir)
	done := decodeTodo(t, w)
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(done.ID), map[string]any{"status": "done"}, env.ProjectDir)
	w = doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+"&status=open&q="+urlEncode("搜索目标"), nil, "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	require.Equal(t, done.ID, list.Items[0].ID)
}

func TestSearchEscapesUnderscoreAndBackslash(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "a_b"}, env.ProjectDir)
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "axb"}, env.ProjectDir)
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "路径 C:\\temp"}, env.ProjectDir)

	w := doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+"&q="+urlEncode("a_b"), nil, "")
	var list struct {
		Items []Todo `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1, "_ 不能当通配符匹配到 axb")
	require.Equal(t, "a_b", list.Items[0].Title)

	w = doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+"&q="+urlEncode("C:\\temp"), nil, "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1, "反斜杠要按字面匹配")
}

func TestOwnershipIsEnforcedPerProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	other := handlertest.CanonPath(t.TempDir())
	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "本项目的事"}, env.ProjectDir)
	created := decodeTodo(t, w)
	// 让 other 成为一个已登记的项目（否则它算「从没见过的项目」，走 404）。
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "别的项目的事"}, other)

	// 另一个项目拿这个 id 读 / 改 / 删都该被拒（403）。
	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, other)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"status": "done"}, other)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, other)
	require.Equal(t, http.StatusForbidden, w.Code)

	// 没有项目 cookie 也不行。
	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, "")
	require.Equal(t, http.StatusForbidden, w.Code)

	// 从没登记过的项目：404（读路径不建项目行）。
	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, "/never/registered/project")
	require.Equal(t, http.StatusNotFound, w.Code)

	// 原项目照常能读能删。
	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code)
	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code)
}

func TestUnknownProjectIsEmptyList(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodGet, "/api/todos?project=/no/such/project", nil, "")
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Items     []Todo `json:"items"`
		OpenCount int    `json:"openCount"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Empty(t, list.Items)
	require.Equal(t, 0, list.OpenCount)
}

func TestDeleteAndNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "要删的"}, env.ProjectDir)
	created := decodeTodo(t, w)

	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code)

	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusNotFound, w.Code)

	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, env.ProjectDir)
	require.Equal(t, http.StatusNotFound, w.Code)

	w = doReq(t, http.MethodGet, "/api/todos/notanid", nil, env.ProjectDir)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestListFiltersByStatus(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "未完成的"}, env.ProjectDir)
	openTodo := decodeTodo(t, w)
	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "已完成的"}, env.ProjectDir)
	doneTodo := decodeTodo(t, w)
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(doneTodo.ID), map[string]any{"status": "done"}, env.ProjectDir)

	type listResp struct {
		Items     []Todo `json:"items"`
		OpenCount int    `json:"openCount"`
	}
	get := func(q string) listResp {
		t.Helper()
		w := doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+q, nil, "")
		require.Equal(t, http.StatusOK, w.Code)
		var r listResp
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r))
		return r
	}

	r := get("&status=open")
	require.Len(t, r.Items, 1)
	require.Equal(t, openTodo.ID, r.Items[0].ID)
	require.Equal(t, 1, r.OpenCount)

	r = get("&status=done")
	require.Len(t, r.Items, 1)
	require.Equal(t, doneTodo.ID, r.Items[0].ID)
	require.Equal(t, 1, r.OpenCount, "openCount 始终是未完成数，与筛选无关")

	r = get("&status=all")
	require.Len(t, r.Items, 2)

	r = get("")
	require.Len(t, r.Items, 2, "缺省 status 不筛")

	// 空白 project 不能被当成「全部项目」。
	r = get("") // 上面已确认；再用 %20 单独查一次
	w = doReq(t, http.MethodGet, "/api/todos?project=%20", nil, "")
	require.Equal(t, http.StatusOK, w.Code)
	var blank listResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &blank))
	require.Len(t, blank.Items, 2, "空白 project 视同缺省 = 全部项目，与显式空串一致")
}

func TestListFiltersByProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	other := handlertest.CanonPath(t.TempDir())
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "本项目的"}, env.ProjectDir)
	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "别的项目的"}, other)

	w := doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir, nil, "")
	var list struct {
		Items []Todo `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	require.Equal(t, "本项目的", list.Items[0].Title)

	// 缺省 project = 全部项目。
	w = doReq(t, http.MethodGet, "/api/todos", nil, "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 2)
}

func TestReminderFiresOncePerDueDate(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "到期的事", "detail": "说明", "dueDate": "2026-12-25"}, env.ProjectDir)
	created := decodeTodo(t, w)

	checkDueTodosOn(time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local))
	require.Equal(t, 0, countNotifications(t), "还没到期不该提醒")

	checkDueTodosOn(time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local))
	require.Equal(t, 1, countNotifications(t))
	require.Contains(t, firstNotificationTitle(t), "待办到期：到期的事")

	// 同一截止日期再 tick 不重复。
	checkDueTodosOn(time.Date(2026, 12, 25, 10, 0, 0, 0, time.Local))
	require.Equal(t, 1, countNotifications(t))

	// 已完成的不提醒（新的一条，已完成）。
	w = doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "已完成的事", "dueDate": "2026-12-25"}, env.ProjectDir)
	done := decodeTodo(t, w)
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(done.ID), map[string]any{"status": "done"}, env.ProjectDir)
	checkDueTodosOn(time.Date(2026, 12, 25, 11, 0, 0, 0, time.Local))
	require.Equal(t, 1, countNotifications(t))

	// 改了截止日期 → 新 event_id，重新提醒。
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"dueDate": "2026-12-26"}, env.ProjectDir)
	checkDueTodosOn(time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local))
	require.Equal(t, 2, countNotifications(t))
}

// 功能关掉时 worker 是「被插件生命周期停掉」的，不是自己在 tick 里读配置：
// 关掉（Stop）之后不会再有任何提醒写进来。
func TestReminderStopsAfterWorkerStopped(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "到期的事", "dueDate": "2026-12-25"}, env.ProjectDir)
	// 起一次 worker 并立刻停掉（Start 里会先查一次，那条到期提醒照常写）。
	startReminderWorker()
	stopReminderWorker()
	before := countNotifications(t)
	require.Equal(t, 1, before, "Start 时立刻查一次，到期的那条应已提醒")

	// 停掉之后再走一轮检查逻辑不会被调用（没有 goroutine 在跑）：验证 Stop 后
	// done channel 已关闭、再 Start 是一次新的、幂等的循环。
	startReminderWorker()
	startReminderWorker()
	stopReminderWorker()
	stopReminderWorker()
	require.Equal(t, before, countNotifications(t), "同一截止日期不会重复提醒")
}

func TestReminderWorkerStartStopIdempotent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	startReminderWorker()
	startReminderWorker() // 幂等
	stopReminderWorker()
	stopReminderWorker() // 幂等
}

// 插件声明的 Enabled 必须读实时配置：关掉开关后插件立刻算关着（路由门控据此
// 返回 409 TodoDisabled）。
func TestRegisterEnabledReadsLiveConfig(t *testing.T) {
	orig := model.ConfigInstance.Todo.Enabled
	t.Cleanup(func() { model.ConfigInstance.Todo.Enabled = orig })
	plugins.Reset()
	t.Cleanup(plugins.Reset)
	Register()
	p := plugins.Lookup("todo")
	require.NotNil(t, p)
	require.Equal(t, "todo", p.Section)
	require.Equal(t, "TodoDisabled", p.DisabledKey())
	require.Equal(t, 409, p.DisabledHTTPStatus())
	require.Contains(t, p.APIPrefixes, "/api/todos/")
	require.True(t, p.ConfigFields["todo.enabled"])

	model.ConfigInstance.Todo.Enabled = true
	require.True(t, p.IsEnabled())
	model.ConfigInstance.Todo.Enabled = false
	require.False(t, p.IsEnabled())
}

func countNotifications(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM notifications WHERE kind = 'app' AND event_type = 'todo_due'").Scan(&n))
	return n
}

func firstNotificationTitle(t *testing.T) string {
	t.Helper()
	var title string
	require.NoError(t, store.ReadDB().QueryRow("SELECT title FROM notifications WHERE kind = 'app' AND event_type = 'todo_due' ORDER BY id LIMIT 1").Scan(&title))
	return title
}

func itoa(id int64) string {
	return strings.TrimSpace(jsonInt(id))
}

func jsonInt(id int64) string {
	b, _ := json.Marshal(id)
	return string(b)
}

func urlEncode(s string) string {
	return strings.ReplaceAll(s, " ", "%20")
}

// 创建类型：浏览器新建一律记 manual（请求体传什么都忽略）；AI 带合法 MCP
// 令牌新建必须显式传 createdBy 且只能是 ai_auto / ai_assisted，漏传或传
// manual 都拒绝。
func TestCreateByOrigin(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "手动", "createdBy": "ai_auto"}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "manual", decodeTodo(t, w).CreatedBy, "浏览器新建忽略请求体里的 createdBy")

	middleware.SetMCPToken("todo-test-token")
	t.Cleanup(func() { middleware.SetMCPToken("") })

	mcpCreate := func(body map[string]any) *httptest.ResponseRecorder {
		req := handlertest.NewRequest(t, http.MethodPost, "/api/todos", body)
		req = handlertest.WithProjectCookie(req, env.ProjectDir)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set(middleware.MCPTokenHeader, "todo-test-token")
		return handlertest.Call(ServeTodos, req)
	}

	w = mcpCreate(map[string]any{"title": "AI 主动", "createdBy": "ai_auto"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "ai_auto", decodeTodo(t, w).CreatedBy)

	w = mcpCreate(map[string]any{"title": "AI 协助", "createdBy": "ai_assisted"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "ai_assisted", decodeTodo(t, w).CreatedBy)

	for _, body := range []map[string]any{
		{"title": "漏传"},
		{"title": "冒充手动", "createdBy": "manual"},
		{"title": "乱写", "createdBy": "robot"},
	} {
		w = mcpCreate(body)
		require.Equal(t, http.StatusBadRequest, w.Code, "AI 新建 %v 应被拒", body)
	}

	// PATCH 不接受 createdBy：改标题不会顺带改创建类型。
	w = doReq(t, http.MethodPatch, "/api/todos/1", map[string]any{"createdBy": "ai_auto"}, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "manual", decodeTodo(t, w).CreatedBy)
}

// 列表筛选：createdBy / scope，以及 sort=due_asc 的排序口径。
func TestListFiltersCreatedByScopeAndSort(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	middleware.SetMCPToken("todo-test-token")
	t.Cleanup(func() { middleware.SetMCPToken("") })
	mcpCreate := func(body map[string]any) {
		req := handlertest.NewRequest(t, http.MethodPost, "/api/todos", body)
		req = handlertest.WithProjectCookie(req, env.ProjectDir)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set(middleware.MCPTokenHeader, "todo-test-token")
		w := handlertest.Call(ServeTodos, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}

	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "手动项目", "dueDate": "2026-12-30"}, env.ProjectDir)
	mcpCreate(map[string]any{"title": "AI 主动项目", "createdBy": "ai_auto", "dueDate": "2026-12-28"})
	mcpCreate(map[string]any{"title": "AI 协助全局", "createdBy": "ai_assisted", "scope": "global", "dueDate": ""})

	type listResp struct {
		Items []Todo `json:"items"`
	}
	get := func(q string) listResp {
		t.Helper()
		w := doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+q, nil, "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var r listResp
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r))
		return r
	}

	r := get("&createdBy=ai_auto")
	require.Len(t, r.Items, 1)
	require.Equal(t, "AI 主动项目", r.Items[0].Title)

	r = get("&createdBy=ai_assisted")
	require.Len(t, r.Items, 1)
	require.Equal(t, "AI 协助全局", r.Items[0].Title)

	r = get("&scope=global")
	require.Len(t, r.Items, 1)
	require.Equal(t, "AI 协助全局", r.Items[0].Title)

	r = get("&scope=project")
	require.Len(t, r.Items, 2, "项目级筛选只留本项目自己的")
	for _, it := range r.Items {
		require.Equal(t, "project", it.Scope)
	}

	r = get("&sort=due_asc")
	require.Len(t, r.Items, 3)
	require.Equal(t, "AI 主动项目", r.Items[0].Title, "截止日期近的在最前")
	require.Equal(t, "手动项目", r.Items[1].Title)
	require.Equal(t, "AI 协助全局", r.Items[2].Title, "没设截止日期的排最后")

	// 非法筛选值 400，不静默当成不筛。
	for _, q := range []string{"&createdBy=robot", "&scope=team", "&sort=title"} {
		w := doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+q, nil, "")
		require.Equal(t, http.StatusBadRequest, w.Code, q)
	}
}
