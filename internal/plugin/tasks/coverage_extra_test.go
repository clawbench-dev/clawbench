package tasks

import (
	"fmt"
	"net/http"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureWorkflowTarget_Errors(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	assert.Error(t, ensureWorkflowTarget(env.ProjectDir, "  "))
	assert.Error(t, ensureWorkflowTarget(env.ProjectDir, "no-such-workflow"))

	_, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS workflows (id TEXT PRIMARY KEY, project_id INTEGER)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, project_id) VALUES ('wf-other', 999999)`)
	require.NoError(t, err)
	assert.Error(t, ensureWorkflowTarget(env.ProjectDir, "wf-other"))

	// 同项目的半成品流程（工作流插件报「还不能跑」）也不允许绑定。
	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, project_id) VALUES ('wf-half', ?)`, projectID)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, project_id) VALUES ('wf-ok', ?)`, projectID)
	require.NoError(t, err)
	oldHook := service.WorkflowRunnableHook
	service.WorkflowRunnableHook = func(id string) string {
		if id == "wf-half" {
			return "节点「a」还没有选择专家"
		}
		return ""
	}
	t.Cleanup(func() { service.WorkflowRunnableHook = oldHook })
	err = ensureWorkflowTarget(env.ProjectDir, "wf-half")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not runnable")
	assert.Contains(t, err.Error(), "还没有选择专家")
	// 能跑的流程照常放行。
	assert.NoError(t, ensureWorkflowTarget(env.ProjectDir, "wf-ok"))
}

func TestServeTasks_TargetKindValidation(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)

	// Unknown target kind.
	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", map[string]any{
		"name": "x", "agent_id": "a", "prompt": "p", "cron_expr": "* * * * *", "target_kind": "bogus",
	}), env.ProjectDir)
	w := callHandler(ServeTasks, req)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TaskTargetKindInvalid")

	// Missing name.
	req = withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", map[string]any{
		"agent_id": "a", "prompt": "p", "cron_expr": "* * * * *",
	}), env.ProjectDir)
	w = callHandler(ServeTasks, req)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TaskFieldsRequired")

	// Workflow kind without a workflow id.
	req = withProjectCookie(newRequest(t, http.MethodPost, "/api/tasks", map[string]any{
		"name": "wf", "target_kind": "workflow", "cron_expr": "* * * * *",
	}), env.ProjectDir)
	w = callHandler(ServeTasks, req)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "workflow is required")
}

func TestServeTaskByID_UpdateTargetKind(t *testing.T) {
	env, teardown := setupTestEnv(t)
	t.Cleanup(teardown)
	origTasksEnabled := model.TasksEnabled
	t.Cleanup(func() { model.TasksEnabled = origTasksEnabled })
	model.TasksEnabled = true

	s := service.NewScheduler()
	t.Cleanup(s.Stop)
	service.GlobalScheduler = s
	t.Cleanup(func() { service.GlobalScheduler = nil })

	task := &model.ScheduledTask{
		ProjectPath: env.ProjectDir,
		Name:        "kind",
		CronExpr:    "0 3 * * *",
		AgentID:     "a1",
		Prompt:      "p",
		RepeatMode:  "unlimited",
	}
	require.NoError(t, s.AddTask(task))
	path := fmt.Sprintf("/api/tasks/%d", task.ID)

	// Invalid kind.
	req := withProjectCookie(newRequest(t, http.MethodPut, path, map[string]any{"target_kind": "bogus"}), env.ProjectDir)
	w := callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "TaskTargetKindInvalid")

	// Workflow kind with missing workflow id.
	req = withProjectCookie(newRequest(t, http.MethodPut, path, map[string]any{"target_kind": "workflow"}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "workflow is required")

	// Workflow kind with a workflow in another project.
	_, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS workflows (id TEXT PRIMARY KEY, project_id INTEGER)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, project_id) VALUES ('wf-x', 999999)`)
	require.NoError(t, err)
	req = withProjectCookie(newRequest(t, http.MethodPut, path, map[string]any{
		"target_kind": "workflow", "workflow_id": "wf-x",
	}), env.ProjectDir)
	w = callHandler(ServeTaskByID, req)
	assertStatus(t, w, http.StatusBadRequest)
	assert.Contains(t, w.Body.String(), "another project")
}
