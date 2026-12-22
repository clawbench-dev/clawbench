package workflow

import (
	"context"
	"errors"
	"fmt"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// hooks.go 把工作流引擎接到定时任务上（规格 7.4）。
//
// 调度器到点只负责建运行和执行记录；运行结束后由引擎回写 task_executions
// 并发通知（service.SettleWorkflowTaskRun）。引擎仍在插件里，service 只暴露
// 一个窄钩子。

// registerSchedulerHook 在插件登记时安装钩子。
func registerSchedulerHook() {
	service.SetWorkflowTaskRunner(func(ctx context.Context, req service.WorkflowTaskRequest) (service.WorkflowTaskStart, error) {
		return startTaskRun(req)
	})
}

// startTaskRun 是定时触发的一半：创建运行并立即返回。
func startTaskRun(req service.WorkflowTaskRequest) (service.WorkflowTaskStart, error) {
	if req.WorkflowID == "" {
		return service.WorkflowTaskStart{}, errors.New("task has no workflow bound")
	}
	wf, err := getWorkflow(req.WorkflowID)
	if err != nil {
		return service.WorkflowTaskStart{}, err
	}
	if wf == nil {
		return service.WorkflowTaskStart{}, errors.New("workflow deleted")
	}
	projectID, err := store.ProjectIDForPath(req.ProjectPath)
	if err != nil {
		return service.WorkflowTaskStart{}, err
	}
	if wf.ProjectID != projectID {
		return service.WorkflowTaskStart{}, errors.New("workflow belongs to another project")
	}
	run, err := CreateRun(StartParams{
		ProjectPath: req.ProjectPath,
		WorkflowID:  req.WorkflowID,
		Input:       req.Input,
		Trigger:     TriggerCron,
		TriggerRef:  fmt.Sprintf("%d", req.TaskID),
	})
	if err != nil {
		return service.WorkflowTaskStart{}, err
	}
	// 定时运行没人盯着：进入等待状态要有上限（规格 9.5，P5 接）。
	StartRun(run)
	return service.WorkflowTaskStart{
		RunID:     run.ID,
		SessionID: run.SessionID,
		Cancel:    func() { _ = CancelRun(run.ID) },
	}, nil
}

var _ = model.GetAgent

// nodeSessionsForRunSession 按运行会话 id 找到本次运行用过的节点会话。
func nodeSessionsForRunSession(runSessionID string) []string {
	if runSessionID == "" || !dbReady() {
		return nil
	}
	var runID string
	if err := readDB().QueryRow(`SELECT id FROM workflow_runs WHERE session_id = ?`, runSessionID).Scan(&runID); err != nil {
		return nil
	}
	sids, err := allNodeSessions(runID)
	if err != nil {
		return nil
	}
	return sids
}
