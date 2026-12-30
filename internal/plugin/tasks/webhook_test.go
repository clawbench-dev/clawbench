package tasks

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createWebhookTask seeds one active webhook task and returns its id.
func createWebhookTask(t *testing.T, projectDir, token string) int64 {
	t.Helper()
	task := &model.ScheduledTask{
		ProjectPath:  projectDir,
		Name:         "hook",
		AgentID:      "a1",
		Prompt:       "handle {{webhookBody}}",
		TriggerMode:  "webhook",
		WebhookToken: token,
		RepeatMode:   "unlimited",
	}
	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })
	require.NoError(t, s.AddTask(task))
	return task.ID
}

// TestServeTaskWebhook_RejectsUnknownTokenAndMethod covers the two failure
// answers that must not leak anything: an unknown token is a plain 404, and a
// non-POST is 405.
func TestServeTaskWebhook_RejectsUnknownTokenAndMethod(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })
	_ = env

	req := httptest.NewRequest(http.MethodGet, "/api/webhook/tasks/whatever", http.NoBody)
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusMethodNotAllowed)

	req = httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/does-not-exist", strings.NewReader("x"))
	w = callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusNotFound)
}

// TestServeTaskWebhook_PausedTaskReturnsConflict asserts a paused task answers
// 409 rather than starting a run.
func TestServeTaskWebhook_PausedTaskReturnsConflict(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-paused")
	service.GlobalScheduler.PauseTask(taskID)

	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-paused", strings.NewReader("hi"))
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusConflict)
	assert.Contains(t, w.Body.String(), "TaskWebhookPaused")
}

// TestServeTaskWebhook_TasksDisabledRefuses asserts the tasks master switch
// also gates the public endpoint (it is mounted Public, so the router gate
// does not run in front of it).
func TestServeTaskWebhook_TasksDisabledRefuses(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	createWebhookTask(t, env.ProjectDir, "tok-off")

	model.TasksEnabled = false
	t.Cleanup(func() { model.TasksEnabled = true })

	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-off", strings.NewReader("hi"))
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusConflict)
	assert.Contains(t, w.Body.String(), "TasksDisabled")
}

// TestServeTaskWebhook_BodyTooLarge asserts the body cap is enforced with 413.
func TestServeTaskWebhook_BodyTooLarge(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	createWebhookTask(t, env.ProjectDir, "tok-big")

	body := strings.Repeat("x", webhookMaxBodyBytes+10)
	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-big", strings.NewReader(body))
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusRequestEntityTooLarge)
}

// TestServeTasks_CreateWebhookTask_GeneratesToken asserts creating a webhook
// task mints a token (the URL the user copies) and needs no cron expression.
func TestServeTasks_CreateWebhookTask_GeneratesToken(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	body := map[string]any{
		"name": "hook", "agent_id": "a1", "prompt": "p", "trigger_mode": "webhook",
	}
	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", body), env.ProjectDir)
	w := callHandler(ServeTasks, req)
	assertOK(t, w)
	var resp struct {
		Task struct {
			ID           int64  `json:"id"`
			TriggerMode  string `json:"triggerMode"`
			WebhookToken string `json:"webhookToken"`
		} `json:"task"`
	}
	decodeRespJSON(t, w.Body, &resp)
	assert.Equal(t, "webhook", resp.Task.TriggerMode)
	assert.NotEmpty(t, resp.Task.WebhookToken)
	assert.NotZero(t, resp.Task.ID)
}

// TestServeTaskByID_RegenerateWebhookToken asserts the rotate action returns a
// new token that differs from the old one.
func TestServeTaskByID_RegenerateWebhookToken(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-old")
	task, err := service.GetTaskByID(taskID)
	require.NoError(t, err)
	oldToken := task.WebhookToken

	req := withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(taskID, 10),
		map[string]any{"action": "regenerateWebhookToken"}), env.ProjectDir)
	w := callHandler(ServeTaskByID, req)
	assertOK(t, w)
	var resp struct {
		WebhookToken string `json:"webhookToken"`
	}
	decodeRespJSON(t, w.Body, &resp)
	assert.NotEmpty(t, resp.WebhookToken)
	assert.NotEqual(t, oldToken, resp.WebhookToken)

	// The old URL stops resolving.
	_, err = service.GetTaskByWebhookToken(oldToken)
	assert.Error(t, err)
}

// TestServeTaskByID_TriggerRejectsWebhookTask asserts a webhook task has no
// manual run: its prompt is written against the request context, so a manual
// trigger would execute with unsubstituted placeholders.
func TestServeTaskByID_TriggerRejectsWebhookTask(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-manual")

	req := withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(taskID, 10),
		map[string]any{"action": "trigger"}), env.ProjectDir)
	w := callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusConflict)
	assert.Contains(t, w.Body.String(), "TaskWebhookTriggerUnsupported")
}

// TestServeTaskWebhook_SuccessTriggersRun asserts a valid POST answers 200 with
// the task id (the run itself starts in the background).
func TestServeTaskWebhook_SuccessTriggersRun(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-ok")

	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-ok", strings.NewReader(`{"a":1}`))
	req.Header.Set("Content-Type", "application/json")
	w := callHandler(ServeTaskWebhook, req)
	assertOK(t, w)
	assert.Contains(t, w.Body.String(), `"taskId":`+strconv.FormatInt(taskID, 10))

	// The run is started in a goroutine, and it writes to the DB (PauseTask when
	// the seeded agent id does not exist). Without waiting for it to settle the
	// teardown closes the DB under it and the write panics in store.WriteExec
	// (reproduced on the Windows runner). Wait for the task's running flag to
	// clear before the test returns.
	waitTaskIdle(t, taskID)
}

// TestServeTaskWebhook_BusyReturns429 asserts a task that is already running
// answers 429 so the sender can retry instead of the call vanishing.
func TestServeTaskWebhook_BusyReturns429(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-busy")

	// Hold the task's single-flight flag, exactly as a running execution does.
	service.GlobalScheduler.MarkTaskRunning(taskID)
	t.Cleanup(func() { service.GlobalScheduler.UnmarkTaskRunning(taskID) })

	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-busy", strings.NewReader("x"))
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusTooManyRequests)
	assert.Contains(t, w.Body.String(), "TaskWebhookBusy")
}

// TestServeTaskByID_SwitchToWebhookRotatesToken asserts switching a task from
// another trigger mode into webhook mints a fresh token (an old leaked token
// must not come back to life), while an edit that stays in webhook mode keeps it.
func TestServeTaskByID_SwitchToWebhookRotatesToken(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	// A cron task first.
	body := map[string]any{
		"name": "switcher", "agent_id": "a1", "prompt": "p",
		"trigger_mode": "cron", "cron_expr": "0 3 * * *",
	}
	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", body), env.ProjectDir)
	w := callHandler(ServeTasks, req)
	assertOK(t, w)
	var created struct {
		Task struct {
			ID int64 `json:"id"`
		} `json:"task"`
	}
	decodeRespJSON(t, w.Body, &created)
	id := created.Task.ID

	// Switch to webhook: token minted.
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(id, 10),
		map[string]any{"trigger_mode": "webhook"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertOK(t, w)
	var first struct {
		Task struct {
			WebhookToken string `json:"webhookToken"`
		} `json:"task"`
	}
	decodeRespJSON(t, w.Body, &first)
	require.NotEmpty(t, first.Task.WebhookToken)

	// A prompt edit that stays in webhook mode keeps the same token.
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(id, 10),
		map[string]any{"prompt": "new prompt"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertOK(t, w)
	var second struct {
		Task struct {
			WebhookToken string `json:"webhookToken"`
		} `json:"task"`
	}
	decodeRespJSON(t, w.Body, &second)
	assert.Equal(t, first.Task.WebhookToken, second.Task.WebhookToken, "an edit in webhook mode must not rotate the token")

	// Leaving and re-entering webhook mode mints a new token.
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(id, 10),
		map[string]any{"trigger_mode": "cron", "cron_expr": "0 4 * * *"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertOK(t, w)
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(id, 10),
		map[string]any{"trigger_mode": "webhook"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertOK(t, w)
	var third struct {
		Task struct {
			WebhookToken string `json:"webhookToken"`
		} `json:"task"`
	}
	decodeRespJSON(t, w.Body, &third)
	assert.NotEqual(t, first.Task.WebhookToken, third.Task.WebhookToken, "re-entering webhook mode must mint a fresh token")
}

// webhook 路径的几条「错就报错、不静默」的守卫：
//   - token 里带斜杠 / 空 token 都是 404（不能借此探测）
//   - 把一个普通任务切成 webhook 模式时会自动发一个 token（URL 是它的地址）
//   - 非 webhook 任务调「重新生成 token」是 400
func TestWebhookGuardsAndUpdateToWebhook(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	// 带斜杠 / 空 token：404。
	for _, path := range []string{"/api/webhook/tasks/a/b", "/api/webhook/tasks/"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("x"))
		w := callHandler(ServeTaskWebhook, req)
		assertStatus(t, w, http.StatusNotFound)
	}

	// 建一条普通 cron 任务，再把它改成 webhook：应当补上一个 token。
	body := map[string]any{
		"name": "plain", "agent_id": "a1", "prompt": "p", "cron_expr": "0 3 * * *",
	}
	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", body), env.ProjectDir)
	w := callHandler(ServeTasks, req)
	assertOK(t, w)
	var created struct {
		Task struct {
			ID int64 `json:"id"`
		} `json:"task"`
	}
	decodeRespJSON(t, w.Body, &created)
	path := "/api/tasks/" + strconv.FormatInt(created.Task.ID, 10)

	req = withProjectCookie(newRequest(t, http.MethodPut, path,
		map[string]any{"trigger_mode": "webhook"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertOK(t, w)
	task, err := service.GetTaskByID(created.Task.ID)
	require.NoError(t, err)
	assert.Equal(t, model.TriggerModeWebhook, task.TriggerMode)
	assert.NotEmpty(t, task.WebhookToken, "切成 webhook 模式要自动发一个 token")

	// 非 webhook 任务调「重新生成 token」→ 400。
	other := createWebhookTask(t, env.ProjectDir, "tok-other")
	otherTask, err := service.GetTaskByID(other)
	require.NoError(t, err)
	otherTask.TriggerMode = model.TriggerModeCron
	otherTask.CronExpr = "0 3 * * *"
	require.NoError(t, s.UpdateTask(otherTask))
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(other, 10),
		map[string]any{"action": "regenerateWebhookToken"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// 一次成功的 webhook 调用：200 + taskId；任务已经在跑时答 429（不静默丢调用）。
func TestServeTaskWebhook_SuccessAndBusy(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-ok")

	// 先占住运行槽，让这次调用走 busy 分支。
	service.GlobalScheduler.MarkTaskRunning(taskID)
	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-ok", strings.NewReader("payload"))
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusTooManyRequests)
	assert.Contains(t, w.Body.String(), "TaskWebhookBusy")

	// 放掉运行槽：这一次应当 200 并回 taskId。
	service.GlobalScheduler.UnmarkTaskRunning(taskID)
	req = httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-ok", strings.NewReader("payload"))
	req.Header.Set("Content-Type", "text/plain")
	w = callHandler(ServeTaskWebhook, req)
	assertOK(t, w)
	var resp struct {
		OK     bool  `json:"ok"`
		TaskID int64 `json:"taskId"`
	}
	decodeRespJSON(t, w.Body, &resp)
	assert.True(t, resp.OK)
	assert.Equal(t, taskID, resp.TaskID)

	// Same as SuccessTriggersRun: the background run must settle before the
	// teardown closes the DB under it.
	waitTaskIdle(t, taskID)
}

// 「重新生成 token」的管理端守卫：任务不存在 404、跨项目 403、非 webhook 任务 400。
func TestServeWebhookTokenRegenerate_Guards(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	taskID := createWebhookTask(t, env.ProjectDir, "tok-guard")

	// 不存在的任务。
	req := withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/99999",
		map[string]any{"action": "regenerateWebhookToken"}), env.ProjectDir)
	w := callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusNotFound)

	// 另一个项目的 cookie：403。
	other := t.TempDir()
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(taskID, 10),
		map[string]any{"action": "regenerateWebhookToken"}), other)
	w = callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusForbidden)

	// 总开关关着：409（重新生成是重新武装的动作）。
	model.TasksEnabled = false
	t.Cleanup(func() { model.TasksEnabled = true })
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(taskID, 10),
		map[string]any{"action": "regenerateWebhookToken"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusConflict)
}

// A webhook task that disappears (or whose scheduler got switched off) between
// the token lookup and the trigger must answer 404, not a 200 for a run that
// never started. The scheduler is switched off here so the trigger returns
// Dropped without touching the task row.
func TestServeTaskWebhook_DroppedReturns404(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	createWebhookTask(t, env.ProjectDir, "tok-dropped")

	// The token lookup still succeeds (the task row exists, the master switch
	// is model.TasksEnabled), but the scheduler itself is off → Dropped.
	service.GlobalScheduler.SetEnabled(false)
	t.Cleanup(func() { service.GlobalScheduler.SetEnabled(true) })

	req := httptest.NewRequest(http.MethodPost, "/api/webhook/tasks/tok-dropped", strings.NewReader("x"))
	w := callHandler(ServeTaskWebhook, req)
	assertStatus(t, w, http.StatusNotFound)
	assert.Contains(t, w.Body.String(), "NotFound")
}

// waitTaskIdle waits until the scheduler's running flag for taskID is cleared,
// i.e. the background execution goroutine has returned. The webhook trigger
// starts executeTask in a goroutine and the test teardown closes the DB, so a
// test that returns first can crash the run with a nil-DB write.
//
// The probe is the trigger's own single-flight claim: a successful claim means
// the run had NOT finished (and the claim is handed straight back, so the flag
// stays cleared); a refusal means the goroutine still holds it.
func waitTaskIdle(t *testing.T, taskID int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, busy := service.GlobalScheduler.TriggerTaskLoadOrStore(taskID); !busy {
			return
		}
		service.GlobalScheduler.UnmarkTaskRunning(taskID)
		if time.Now().After(deadline) {
			t.Fatalf("task %d still running after 10s", taskID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
