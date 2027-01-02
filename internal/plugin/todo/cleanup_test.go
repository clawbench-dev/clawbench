package todo

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"clawbench/internal/handlertest"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// makeDone creates a todo and marks it done with a fixed done_at, bypassing the
// handler (which always stamps "now").
func makeDone(t *testing.T, title, projectDir string, doneAt time.Time) int64 {
	t.Helper()
	w := doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": title}, projectDir)
	created := decodeTodo(t, w)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, err := store.WriteExec("UPDATE todos SET status = 'done', done_at = ? WHERE id = ?",
		todoTimestamp(doneAt), created.ID)
	require.NoError(t, err)
	return created.ID
}

func setTodoRetention(t *testing.T, enabled bool, days int) {
	t.Helper()
	orig := model.ConfigInstance.Todo
	model.ConfigInstance.Todo.RetentionEnabled = enabled
	model.ConfigInstance.Todo.RetentionDays = days
	t.Cleanup(func() {
		model.ConfigInstance.Todo = orig
		lastDoneCleanup.Store(0)
	})
	lastDoneCleanup.Store(0)
}

func TestCleanupDoneTodos_DeletesOnlyExpiredCompleted(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setTodoRetention(t, true, 30)

	now := time.Now()
	oldDone := makeDone(t, "早就完成的事", env.ProjectDir, now.AddDate(0, 0, -40))
	freshDone := makeDone(t, "刚完成的事", env.ProjectDir, now.AddDate(0, 0, -5))
	openID := decodeTodo(t, doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "还没做"}, env.ProjectDir)).ID

	removed, err := maybeCleanupDoneTodosAt(now)
	require.NoError(t, err)
	require.EqualValues(t, 1, removed)

	_, err = getTodo(oldDone)
	require.ErrorIs(t, err, errTodoNotFound, "超过保留期的已完成待办应被删掉")
	_, err = getTodo(freshDone)
	require.NoError(t, err, "窗口内的已完成待办保留")
	_, err = getTodo(openID)
	require.NoError(t, err, "未完成待办永远不删")
}

func TestCleanupDoneTodos_KeepsGlobalTodos(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setTodoRetention(t, true, 1)

	// 全局待办（project_id = 0）即使早就完成也不自动清理，与手动清空同口径。
	id := makeDone(t, "全局已完成", env.ProjectDir, time.Now().AddDate(0, 0, -100))
	_, err := store.WriteExec("UPDATE todos SET project_id = 0 WHERE id = ?", id)
	require.NoError(t, err)

	removed, err := maybeCleanupDoneTodosAt(time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 0, removed)
	_, err = getTodo(id)
	require.NoError(t, err)
}

func TestCleanupDoneTodos_KeepsDoneWithoutDoneAt(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setTodoRetention(t, true, 1)

	id := makeDone(t, "没有完成时间的旧数据", env.ProjectDir, time.Now().AddDate(0, 0, -100))
	_, err := store.WriteExec("UPDATE todos SET done_at = '' WHERE id = ?", id)
	require.NoError(t, err)

	removed, err := maybeCleanupDoneTodosAt(time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 0, removed)
	_, err = getTodo(id)
	require.NoError(t, err, "没有 done_at 的已完成待办无法判断完成时间，不删")
}

func TestCleanupDoneTodos_DisabledDoesNothing(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setTodoRetention(t, false, 1)

	id := makeDone(t, "很老的已完成", env.ProjectDir, time.Now().AddDate(0, 0, -100))
	removed, err := maybeCleanupDoneTodosAt(time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 0, removed)
	_, err = getTodo(id)
	require.NoError(t, err)
}

func TestCleanupDoneTodos_ThrottledWithinInterval(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	setTodoRetention(t, true, 1)

	now := time.Now()
	first := makeDone(t, "第一条", env.ProjectDir, now.AddDate(0, 0, -10))
	removed, err := maybeCleanupDoneTodosAt(now)
	require.NoError(t, err)
	require.EqualValues(t, 1, removed)
	_, err = getTodo(first)
	require.ErrorIs(t, err, errTodoNotFound)

	// 同一轮之后立刻又完成一条：还在节流窗口内，不扫。
	second := makeDone(t, "第二条", env.ProjectDir, now.AddDate(0, 0, -10))
	removed, err = maybeCleanupDoneTodosAt(now.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 0, removed)
	_, err = getTodo(second)
	require.NoError(t, err)

	// 超过节流窗口后才会再扫。
	removed, err = maybeCleanupDoneTodosAt(now.Add(doneCleanupInterval + time.Minute))
	require.NoError(t, err)
	require.EqualValues(t, 1, removed)
	_, err = getTodo(second)
	require.ErrorIs(t, err, errTodoNotFound)
}

func TestClearDoneTodos_OnlyCurrentProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	other := handlertest.CanonPath(t.TempDir())
	require.Equal(t, http.StatusOK, doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "别的项目"}, other).Code)
	otherDone := decodeTodo(t, doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "别的项目已完成"}, other)).ID
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(otherDone), map[string]any{"status": "done"}, other)

	projectDone := decodeTodo(t, doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "本项目已完成"}, env.ProjectDir)).ID
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(projectDone), map[string]any{"status": "done"}, env.ProjectDir)
	projectOpen := decodeTodo(t, doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "本项目未完成"}, env.ProjectDir)).ID

	// 全局已完成待办：清空不能碰它。
	globalDone := decodeTodo(t, doReq(t, http.MethodPost, "/api/todos", map[string]any{"title": "全局已完成"}, env.ProjectDir)).ID
	doReq(t, http.MethodPatch, "/api/todos/"+itoa(globalDone), map[string]any{"status": "done", "scope": "global"}, env.ProjectDir)

	w := doReq(t, http.MethodPost, "/api/todos/clear-done", nil, env.ProjectDir)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		OK      bool  `json:"ok"`
		Removed int64 `json:"removed"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.OK)
	require.EqualValues(t, 1, resp.Removed)

	_, err := getTodo(projectDone)
	require.ErrorIs(t, err, errTodoNotFound, "本项目的已完成待办被清掉")
	_, err = getTodo(projectOpen)
	require.NoError(t, err, "未完成的不动")
	_, err = getTodo(otherDone)
	require.NoError(t, err, "别的项目的已完成待办不动")
	_, err = getTodo(globalDone)
	require.NoError(t, err, "全局待办不动")
}

func TestClearDone_RequiresProjectCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	w := doReq(t, http.MethodPost, "/api/todos/clear-done", nil, "")
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestClearDone_RejectsGet(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// 项目还没登记也先回 405（方法判断在项目存在性判断之前）。
	w := doReq(t, http.MethodGet, "/api/todos/clear-done", nil, env.ProjectDir)
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
