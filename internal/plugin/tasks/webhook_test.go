package tasks

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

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
	assert.Contains(t, w.Body.String(), "TaskEventTriggerUnsupported")
}
