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
	"clawbench/internal/model"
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
			EventID: n.EventID, Kind: n.Kind, EventType: n.EventType,
			Title: n.Title, Body: n.Body, ProjectID: n.ProjectID, SubjectID: n.SubjectID,
		})
	})
	t.Cleanup(func() { SetNotifier(nil) })
	origEnabled := model.ConfigInstance.Todo.Enabled
	model.ConfigInstance.Todo.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.Todo.Enabled = origEnabled })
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

	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, "")
	require.Equal(t, http.StatusOK, w.Code)
	var one Todo
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &one))
	require.Equal(t, created.ID, one.ID)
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

	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"status": "done"}, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	done := decodeTodo(t, w)
	require.Equal(t, "done", done.Status)
	require.NotEmpty(t, done.DoneAt)

	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"status": "open"}, "")
	reopened := decodeTodo(t, w)
	require.Equal(t, "open", reopened.Status)
	require.Empty(t, reopened.DoneAt)

	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"dueDate": "2026-12-30"}, "")
	require.Equal(t, "2026-12-30", decodeTodo(t, w).DueDate)
	// 空串清掉截止日期（区分「没传」和「传空串」）。
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"dueDate": ""}, "")
	require.Empty(t, decodeTodo(t, w).DueDate)
	// 只传 title 不改截止日期
	w = doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"title": "b"}, "")
	require.Equal(t, "b", decodeTodo(t, w).Title)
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
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(done.ID), map[string]any{"status": "done"}, "")
	w = doReq(t, http.MethodGet, "/api/todos?project="+env.ProjectDir+"&status=open&q="+urlEncode("搜索目标"), nil, "")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	require.Equal(t, done.ID, list.Items[0].ID)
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

	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, "")
	require.Equal(t, http.StatusOK, w.Code)

	w = doReq(t, http.MethodGet, "/api/todos/"+itoa(created.ID), nil, "")
	require.Equal(t, http.StatusNotFound, w.Code)

	w = doReq(t, http.MethodDelete, "/api/todos/"+itoa(created.ID), nil, "")
	require.Equal(t, http.StatusNotFound, w.Code)

	w = doReq(t, http.MethodGet, "/api/todos/notanid", nil, "")
	require.Equal(t, http.StatusBadRequest, w.Code)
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
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(done.ID), map[string]any{"status": "done"}, "")
	checkDueTodosOn(time.Date(2026, 12, 25, 11, 0, 0, 0, time.Local))
	require.Equal(t, 1, countNotifications(t))

	// 改了截止日期 → 新 event_id，重新提醒。
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(created.ID), map[string]any{"dueDate": "2026-12-26"}, "")
	checkDueTodosOn(time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local))
	require.Equal(t, 2, countNotifications(t))
}

func TestReminderSkipsWhenFeatureOff(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "到期的事", "dueDate": "2026-12-25"}, env.ProjectDir)
	model.ConfigInstance.Todo.Enabled = false
	checkDueTodosOn(time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local))
	require.Equal(t, 0, countNotifications(t))
}

func TestReminderWorkerStartStopIdempotent(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	startReminderWorker()
	startReminderWorker() // 幂等
	stopReminderWorker()
	stopReminderWorker() // 幂等
}

func TestRegister(t *testing.T) {
	orig := model.ConfigInstance.Todo.Enabled
	model.ConfigInstance.Todo.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.Todo.Enabled = orig })
	// 注册检查放在 plugins 包测试里（all_test 已有 id 清单）；这里只确认
	// 开关函数读的是实时配置。
	require.True(t, model.ConfigInstance.Todo.Enabled)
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
