package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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
	// 归档/删除运行会话时把对应运行结束掉（见 cancelRunsForSession）。
	service.SetWorkflowRunCancelHook(cancelRunsForSession)
	// 提问卡片的答案喂回正在等回答的节点执行。
	service.SetWorkflowCardAnswerHook(deliverCardAnswerToNode)
}

// deliverCardAnswerToNode 把节点会话里提问卡的答案送回工作流引擎。
//
// 只在「这条节点会话确实是一次正在等回答的执行」时接管；其他情况返回 false，
// 调用方按普通会话发送。AnswerQuestion 自己会写节点会话的用户消息、记人工补充、
// 标 pending 并重新调度，所以这里不重复发消息。
func deliverCardAnswerToNode(sessionID, content string) bool {
	if sessionID == "" || strings.TrimSpace(content) == "" {
		return false
	}
	runID, nodeID, ok := findWaitingNodeForSession(sessionID)
	if !ok {
		return false
	}
	if _, err := AnswerQuestion(runID, nodeID, content); err != nil {
		slog.Warn("workflow: resume node from card answer failed",
			"session", sessionID, "run", runID, "node", nodeID, "err", err)
		return false
	}
	return true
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
	// 全局流程（project_id=0）任何项目都能绑定定时任务。
	if wf.ProjectID != projectID && wf.ProjectID != 0 {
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

// findWaitingNodeForSession 找这条节点会话对应的、正在等回答的那次节点执行。
func findWaitingNodeForSession(sessionID string) (runID, nodeID string, ok bool) {
	if !dbReady() {
		return "", "", false
	}
	err := readDB().QueryRow(
		`SELECT n.run_id, n.node_id
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE n.session_id = ?
		    AND n.status = 'waiting_input'
		    AND r.status = 'waiting_input'
		  ORDER BY n.started_at DESC LIMIT 1`,
		sessionID,
	).Scan(&runID, &nodeID)
	if err != nil {
		return "", "", false
	}
	return runID, nodeID, true
}
