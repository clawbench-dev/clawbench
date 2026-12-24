package workflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// runner.go 执行单个节点（规格 9.3）。两种节点：
//
//   - agent：建（或复用）隐藏的节点会话 → 登记运行态 → RunTurn（TimelineSessionID=运行会话）
//     → 每节点发 stream_finalize。一个节点在一次运行里只建一条节点会话
//     （见 docs/plans/2026-12-23-workflow-node-single-session-design.md）。
//   - script：直接 service.RunTaskScript，不建会话。
//
// 写回一律走 writeBackNode 的条件 UPDATE：exec_seq 或状态对不上（超时、重试、
// 重启后继续）时丢弃结果，不写库、不广播。

// nodeStart 是一次节点执行的输入。
type nodeStart struct {
	RunID     string
	RunNodeID string
	ExecSeq   int
	Node      Node
	Iteration int
	Attempt   int

	// RunSessionID 是运行会话（TimelineSessionID）。
	RunSessionID string
	// WorkflowName 是快照里的流程名（节点会话标题用）。
	WorkflowName string
	// ProjectPath 是项目目录（脚本的工作目录、智能体的工作目录）。
	ProjectPath string

	// Prompt 是替换变量后的提示词。
	Prompt string
	// Interactive 表示这一轮要用交互模式跑（提问才会被识别成卡片）。
	// allowQuestion 的节点一直是；入口澄清只在手动运行时才是（定时没人回答）。
	Interactive bool
	// AutoApprove 表示本流程开了「自动同意审批」：节点会话创建后打开 auto_approve。
	AutoApprove bool
}

// nodeOutcome 是一次节点执行的结局。
type nodeOutcome struct {
	Status NodeStatus
	Output string
	Error  string
	MsgID  int64
	Routes []string
	// Asked 表示这一轮里模型提了问（提问卡片），仅 nodeOutcome 内部使用。
	Asked bool
	// ClarifyDone 表示入口澄清节点这一轮给了结束标记（规格 9.5.1）。
	// 标记已经从正文里删掉，这里只留信号给引擎判定「可以往下走了」。
	ClarifyDone bool
}

// executeNode 按节点类型执行一次。
func (e *engine) executeNode(ctx context.Context, st nodeStart) nodeOutcome {
	switch st.Node.Type {
	case NodeTypeScript:
		return e.runScriptNode(ctx, st)
	default:
		return e.runAgentNode(ctx, st)
	}
}

// runScriptNode 执行脚本节点。
func (e *engine) runScriptNode(ctx context.Context, st nodeStart) nodeOutcome {
	timeout := time.Duration(st.Node.TimeoutSec) * time.Second
	workDir := st.ProjectPath
	lang := st.Node.ScriptLanguage
	script := st.Node.Script
	if lang == "python" && !strings.HasPrefix(strings.TrimSpace(script), "#!") {
		// python 节点用 python -c 包一层：RunTaskScript 只会交给登录 shell。
		script = "python3 - <<'CLAWBENCH_PY'\n" + script + "\nCLAWBENCH_PY"
	}

	goRes := service.RunTaskScript(ctx, script, workDir, timeout)
	switch goRes.Outcome {
	case service.ScriptSucceeded:
		out := clipText(goRes.Stdout, maxStepChars*2)
		e.streamScriptMessage(st, 0, out)
		return nodeOutcome{Status: NodeSucceeded, Output: out}
	case service.ScriptCanceled:
		return nodeOutcome{Status: NodeFailed, Error: "脚本已取消"}
	case service.ScriptTimedOut:
		e.streamScriptMessage(st, -1, "脚本超时")
		return nodeOutcome{Status: NodeFailed, Error: fmt.Sprintf("脚本超时（%d 秒）", st.Node.TimeoutSec)}
	default:
		msg := strings.TrimSpace(goRes.Stderr)
		if msg == "" && goRes.Err != nil {
			msg = goRes.Err.Error()
		}
		e.streamScriptMessage(st, goRes.ExitCode, msg)
		return nodeOutcome{
			Status: NodeFailed,
			Output: clipText(goRes.Stdout, maxStepChars*2),
			Error:  fmt.Sprintf("脚本退出码 %d：%s", goRes.ExitCode, clipText(msg, 500)),
		}
	}
}

// runAgentNode 执行智能体节点。
//
//nolint:gocyclo // 建会话 → 领执行权 → 跑一轮 → 映射结局，顺序流程；拆分会让多段 defer/上下文传递变形
func (e *engine) runAgentNode(ctx context.Context, st nodeStart) nodeOutcome {
	agentID := st.Node.AgentID
	backend := backendForAgent(agentID)
	if backend == "" {
		return nodeOutcome{Status: NodeFailed, Error: "专家不存在：" + agentID}
	}

	// 一个节点在一次运行里只建一条节点会话（2026-12-23 方案）：循环多轮、
	// 回答提问续跑、手动重跑都复用；只有自动失败重试（attempt > 0）新开。
	// 会话被清理掉了（查不到）也新开，不能让节点跑不起来。
	nodeSess := reusableNodeSession(st.RunID, st.Node.ID, st.Attempt)
	created := false
	if nodeSess == "" {
		var err error
		nodeSess, err = service.CreateSessionWithLockedTitle(
			st.ProjectPath, backend,
			fmt.Sprintf("%s · %s", st.WorkflowName, st.Node.Name),
			agentID, st.Node.Model, "workflow", store.SessionTypeWorkflowNode,
		)
		if err != nil {
			return nodeOutcome{Status: NodeFailed, Error: "创建节点会话失败：" + err.Error()}
		}
		created = true
	}
	if created {
		// 节点会话是「群成员行」那种形态：显示名走 agent_name。
		if serr := service.SetMemberAgentName(nodeSess, st.Node.Name); serr != nil {
			slog.Warn("workflow: set node session name failed", "session", nodeSess, "err", serr)
		}
		// 流程级「自动同意审批」：打开后该节点遇到的权限申请自动通过，不卡流程。
		if st.AutoApprove {
			if aerr := service.UpdateSessionAutoApprove(nodeSess, true); aerr != nil {
				slog.Warn("workflow: enable auto approve failed", "session", nodeSess, "err", aerr)
			}
		}
	}
	if uerr := setRunNodeSession(st.RunNodeID, st.ExecSeq, nodeSess, 0); uerr != nil {
		slog.Warn("workflow: record node session failed", "node_row", st.RunNodeID, "err", uerr)
	}

	// 节点会话必须能被取消：没有登记执行，CancelSession 是空操作
	// （session_runtime.go：没有 runner 就没有可中断的执行）。
	turnCtx, cancel := context.WithTimeout(ctx, time.Duration(st.Node.TimeoutSec)*time.Second)
	defer cancel()

	claimed, created := service.TryClaimSessionRun(nodeSess)
	if !created {
		// 同一节点会话有人正在跑：拒绝并发（同一节点同一运行只一条会话，
		// 正常情况下不会撞；撞上说明上一次执行还没收尾）。
		return nodeOutcome{Status: NodeFailed, Error: "节点会话正忙，拒绝并发执行"}
	}
	defer service.FinishClaimedSessionRun(claimed, nodeSess)

	mode := service.ModeScheduled
	if st.Interactive {
		mode = service.ModeInteractive
	}

	fileDir := service.ResolveFileDir(st.ProjectPath)
	req := service.BuildChatRequest(st.Prompt, nodeSess, st.ProjectPath, backend, agentID,
		st.Node.Model, st.Node.ThinkingEffort, st.Node.ModeID, fileDir, false)
	// 节点会话没有 chat_history，BuildChatRequest 会判 SessionHasMissing → 不 resume，
	// 第二轮（回答提问 / 重试）就会开新会话、丢上下文。按 external_session_id 修正。
	service.ApplyNodeResumeOverrides(&req, nodeSess, agentID)

	res := service.RunTurn(service.TurnSpec{
		Ctx:                    turnCtx,
		Mode:                   mode,
		ProjectPath:            st.ProjectPath,
		BackendName:            backend,
		SessionID:              nodeSess,
		AgentID:                agentID,
		TimelineSessionID:      st.RunSessionID,
		SpeakerID:              nodeSess,
		SuppressRecommendation: true,
		DrainOnFinalize:        true,
		ChatReq:                req,
		FileDir:                fileDir,
	})

	// 这个节点的气泡到此为止：发 stream_finalize 只收这个气泡，不结束整条运行。
	emitNodeFinalize(st.RunSessionID, res.MsgID)
	e.recordNodeMessage(st.RunNodeID, st.ExecSeq, res.MsgID)

	// 停在提问上：不写产出、不推进。
	if res.Asked {
		return nodeOutcome{Status: NodeWaitingInput, MsgID: res.MsgID, Asked: true}
	}
	if res.Err != "" {
		return nodeOutcome{Status: NodeFailed, Error: res.Err, MsgID: res.MsgID}
	}
	if res.CancelReason != "" {
		return nodeOutcome{Status: NodeFailed, Error: "已取消", MsgID: res.MsgID}
	}
	if !res.ReceivedTerminal {
		return nodeOutcome{Status: NodeFailed, Error: "专家进程异常结束（没有收到终止事件）", MsgID: res.MsgID}
	}
	if res.AbnormalReason != "" {
		return nodeOutcome{Status: NodeFailed, Error: res.AbnormalReason, MsgID: res.MsgID}
	}
	// 产出取这条消息在运行会话里的正文。
	out := assistantOutput(st.RunSessionID, res.MsgID)
	// 路由标签从正文里解析并删掉（气泡里不该出现引擎标记）。
	return e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: clipText(out, maxStepChars*2), MsgID: res.MsgID})
}

// reusableNodeSession 决定这次执行复用哪条节点会话（空 = 新建）。
//
// 复用条件：自动失败重试（attempt > 0）不复用（不复用半截上下文）；库里
// 已经记过该节点的会话、且会话行还在（隐藏会话不会被人从列表删掉，但历史
// 清理可能删了它）。
func reusableNodeSession(runID, nodeID string, attempt int) string {
	if attempt > 0 {
		return ""
	}
	sid, err := nodeSessionForRun(runID, nodeID)
	if err != nil {
		slog.Warn("workflow: find reusable node session failed", "run", runID, "node", nodeID, "err", err)
		return ""
	}
	if sid == "" || !nodeSessionAlive(sid) {
		return ""
	}
	return sid
}

// nodeSessionAlive 报告节点会话行是否还在（测试替换这一层）。
var nodeSessionAlive = func(sid string) bool { return service.GetSessionType(sid) != "" }

// backendForAgent 返回智能体的后端名（不存在返回空）。
func backendForAgent(agentID string) string {
	a := model.GetAgent(agentID)
	if a == nil {
		return ""
	}
	return a.Backend
}

// assistantOutput 读运行会话里一条助手消息的正文。
func assistantOutput(sessionID string, msgID int64) string {
	if msgID <= 0 {
		return ""
	}
	var content string
	err := readDB().QueryRow(
		`SELECT content FROM chat_history WHERE id = ? AND session_id = ?`,
		msgID, sessionID,
	).Scan(&content)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("workflow: read node output failed", "msg", msgID, "err", err)
		}
		return ""
	}
	return plainTextFromContent(content)
}

// emitNodeFinalize 收尾单个节点气泡（群聊同款，group_orchestrator.go:2468）。
func emitNodeFinalize(runSessionID string, msgID int64) {
	streamHooks.finup(runSessionID, msgID)
}

func defaultNodeFinalize(runSessionID string, msgID int64) {
	ws.EmitToSession(runSessionID, ai.StreamEvent{
		Type:         "stream_finalize",
		StreamFinish: &ai.StreamFinishData{MessageID: msgID},
	})
}

// recordNodeMessage 把这次执行的气泡 id 记到节点记录上（条件更新）。
func (e *engine) recordNodeMessage(nodeRowID string, execSeq int, msgID int64) {
	if msgID <= 0 {
		return
	}
	if _, err := writeExec(
		`UPDATE workflow_run_nodes SET message_id = ? WHERE id = ? AND exec_seq = ?`,
		msgID, nodeRowID, execSeq,
	); err != nil {
		slog.Warn("workflow: record node message failed", "node_row", nodeRowID, "err", err)
	}
}
