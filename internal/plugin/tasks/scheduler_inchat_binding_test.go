package tasks

import (
	"net/http"
	"strconv"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// inChatFixture 造一条普通会话（in-chat 任务的目标），返回它的 id 与 agent。
func inChatFixture(t *testing.T, projectDir, agentID string) string {
	t.Helper()
	sessionID, err := service.CreateSession(projectDir, "claude", "target", agentID, "", "default", "chat")
	require.NoError(t, err)
	return sessionID
}

// TestServeTasks_CreateInChatBinding 确认带 target_session_id 建任务时，
// agent 取自会话（只有它能 resume 那段历史），而不是请求里的 agent_id。
func TestServeTasks_CreateInChatBinding(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	sessionID := inChatFixture(t, env.ProjectDir, "agent-from-session")

	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", map[string]any{
		"name":              "in-chat task",
		"agent_id":          "agent-from-request",
		"prompt":            "check things",
		"cron_expr":         "0 8 * * *",
		"target_session_id": sessionID,
	}), env.ProjectDir)
	w := callHandler(ServeTasks, req)
	assertOK(t, w)

	var tasks []model.ScheduledTask
	rows, err := store.ReadDB().Query(`SELECT agent_id, target_session_id FROM scheduled_tasks`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var task model.ScheduledTask
		require.NoError(t, rows.Scan(&task.AgentID, &task.TargetSessionID))
		tasks = append(tasks, task)
	}
	require.NoError(t, rows.Err())
	require.Len(t, tasks, 1)
	assert.Equal(t, "agent-from-session", tasks[0].AgentID, "agent must come from the target session")
	assert.Equal(t, sessionID, tasks[0].TargetSessionID)
}

// TestServeTasks_CreateInChatRejectsBadSession 确认目标会话不存在/不属于本项目时拒绝。
func TestServeTasks_CreateInChatRejectsBadSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", map[string]any{
		"name":              "in-chat task",
		"prompt":            "check things",
		"cron_expr":         "0 8 * * *",
		"target_session_id": "no-such-session",
	}), env.ProjectDir)
	w := callHandler(ServeTasks, req)
	assertStatus(t, w, http.StatusBadRequest)
}

// TestServeTaskByID_UpdateInChatBinding 确认可以绑定、换绑和解除绑定。
func TestServeTaskByID_UpdateInChatBinding(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	sessionID := inChatFixture(t, env.ProjectDir, "agent-from-session")
	task := &model.ScheduledTask{
		ProjectPath: env.ProjectDir,
		Name:        "standalone",
		CronExpr:    "0 3 * * *",
		AgentID:     "a1",
		Prompt:      "go",
		RepeatMode:  "unlimited",
	}
	require.NoError(t, s.AddTask(task))

	// 绑定：agent 跟着会话走。
	req := withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(task.ID, 10), map[string]any{
		"target_session_id": sessionID,
	}), env.ProjectDir)
	w := callHandler(ServeTaskByID, req)
	assertOK(t, w)

	var got struct {
		AgentID         string `json:"agentId"`
		TargetSessionID string `json:"targetSessionId"`
	}
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT agent_id, target_session_id FROM scheduled_tasks WHERE id = ?", task.ID,
	).
		Scan(&got.AgentID, &got.TargetSessionID))
	assert.Equal(t, sessionID, got.TargetSessionID)
	assert.Equal(t, "agent-from-session", got.AgentID)

	// 解除绑定：target 清空，agent 保留（任务回到"每次新会话"）。
	req = withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(task.ID, 10), map[string]any{
		"target_session_id": "",
	}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertOK(t, w)
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT target_session_id FROM scheduled_tasks WHERE id = ?", task.ID,
	).
		Scan(&got.TargetSessionID))
	assert.Empty(t, got.TargetSessionID)
}

// TestServeTaskByID_UpdateInChatRejectsBadSession 确认换绑到不存在的会话被拒。
func TestServeTaskByID_UpdateInChatRejectsBadSession(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	task := &model.ScheduledTask{
		ProjectPath: env.ProjectDir,
		Name:        "standalone",
		CronExpr:    "0 3 * * *",
		AgentID:     "a1",
		Prompt:      "go",
		RepeatMode:  "unlimited",
	}
	require.NoError(t, s.AddTask(task))

	req := withProjectCookie(newRequest(t, http.MethodPut, "/api/tasks/"+strconv.FormatInt(task.ID, 10), map[string]any{
		"target_session_id": "no-such-session",
	}), env.ProjectDir)
	w := callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusBadRequest)
}
