package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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
	// 归档/删除运行会话时把对应运行结束掉（见 cancelRunsForSession）。
	service.SetWorkflowRunCancelHook(cancelRunsForSession)
	// 提问卡片的答案喂回正在等回答的节点执行。
	service.SetWorkflowCardAnswerHook(deliverCardAnswerToNode)
	// 交接卡上的「提交到下一步」交给引擎：那一步的产出 = 卡里的交接内容。
	service.SetWorkflowHandoffHook(SubmitHandoff)
	// 定时投给某条节点会话的消息：到点那次执行还在就送进去，否则取消。
	service.SetWorkflowNodeSessionChatHook(deliverScheduledToNodeSession)
	// 定时任务绑定流程前问一句「这条流程现在能不能跑」（半成品不允许绑）。
	service.SetWorkflowRunnableHook(WorkflowUnrunnableReason)
}

// deliverScheduledToNodeSession 把一条定时消息送进它所属的节点会话。
//
// 定时消息是按会话 id 存的（节点视图里选定的就是那条节点会话），到点时那次
// 节点执行可能早已结束（运行跑完了、被取消了、又重跑了一次）。已经结束的执行
// 不能复活：返回非空原因，调用方把这条定时消息标成已取消并写明原因。还在
// 等回答 / 正在跑的执行，则把消息作为一次追问送进同一条节点会话。
func deliverScheduledToNodeSession(sessionID, content string, files []model.FileEntry) string {
	if sessionID == "" || strings.TrimSpace(content) == "" {
		return service.ScheduledReasonSessionMissing
	}
	if !dbReady() {
		return service.ScheduledReasonSessionMissing
	}
	// 找这条节点会话最近一次执行。同步做完（便宜的 DB 读），因为它决定这条
	// 定时消息是「已发送」还是「已取消 + 原因」——后者必须落库。
	var runID, nodeID, status, runStatus string
	err := readDB().QueryRow(
		`SELECT n.run_id, n.node_id, n.status, r.status
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE n.session_id = ?
		  ORDER BY n.started_at DESC, n.iteration DESC, n.exec_seq DESC, n.rowid DESC LIMIT 1`,
		sessionID,
	).Scan(&runID, &nodeID, &status, &runStatus)
	if err != nil {
		return service.ScheduledReasonSessionMissing
	}
	// 那次执行已经结束（成功 / 跳过）就不再复活它；整条运行已终态时同理
	// （节点行可能残留 running）。已暂停（paused）的那一步还能聊，所以放行。
	if NodeStatus(status).IsFinished() || RunStatus(runStatus).IsClosed() {
		return service.ScheduledReasonNodeExecutionEnded
	}
	// 真正跑那一轮 AI 是阻塞的（节点超时默认 1800s）：异步做，别卡住调度
	// worker 的扫描循环。判定（上面那次 DB 读）是同步的，所以调用方拿到的
	// 返回值就是这条定时消息该落 sent 还是 cancelled + 原因。
	go func() {
		if err := ChatWithNode(runID, nodeID, content, files, ""); err != nil {
			slog.Warn("workflow: deliver scheduled message to node session failed",
				"session", sessionID, "run", runID, "node", nodeID, "err", err)
		}
	}()
	return ""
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

// findWaitingNodeForSession 找这条节点会话对应的、停在已暂停的那次节点执行。
func findWaitingNodeForSession(sessionID string) (runID, nodeID string, ok bool) {
	if !dbReady() {
		return "", "", false
	}
	err := readDB().QueryRow(
		`SELECT n.run_id, n.node_id
		   FROM workflow_run_nodes n
		   JOIN workflow_runs r ON r.id = n.run_id
		  WHERE n.session_id = ?
		    AND n.status = 'paused'
		    AND r.status IN ('paused','cancelled')
		  ORDER BY n.started_at DESC LIMIT 1`,
		sessionID,
	).Scan(&runID, &nodeID)
	if err != nil {
		return "", "", false
	}
	return runID, nodeID, true
}
