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

	// NodeSessionID 是这次执行要接回的节点会话（空 = 新开一条）。
	//
	// 由 engine.decideLaunch 决定：只有「回答提问后续跑」「服务重启后继续」
	// 这两种同一次执行的延续才带上；其余都是全新的一次执行。
	NodeSessionID string

	// Prompt 是替换变量后的提示词。
	Prompt string
	// Interactive 表示这一轮要用交互模式跑（提问才会被识别成卡片并停下来等人）。
	// 交互模式（Unattended=false）下一直是 true；无人值守时 false。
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

	// 一次执行 = 一条节点会话：只有「回答提问后续跑」「服务重启后继续」这两种
	// 同一次执行的延续才沿用上一条（st.NodeSessionID 由 decideLaunch 给出）；
	// 首次、循环回边、手动重跑、自动失败重试都是全新的一次执行，新开一条会话、
	// 重新喂完整任务书。所以每轮循环的上下文互不相干。
	nodeSess := st.NodeSessionID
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
	// 这一轮实际发给模型的提示词，先当成一条普通用户消息写进节点会话——
	// 节点会话就长得跟普通单聊一样：提示词（用户消息）→ 专家回复。以前它只
	// 记在 workflow_run_nodes.input_prompt 里，靠一个「查看提示词」面板单独展示。
	// 落库时带 source=workflow_prompt 标签，界面据此把它折成一行系统样式的
	// 「这一步的提示词 · N 字」，点开看全文。返回的消息 id 交给 BuildChatRequest，
	// 内置专家重放历史时就不会把这句话再发一遍给模型。
	promptMsgID := emitNodePrompt(st.ProjectPath, st.RunSessionID, nodeSess, st.Prompt)
	// 模型 / 思考深度 / 模式：**用户在这条节点会话里改过就优先**（会话 pick），
	// 没改过才用画布上该节点的配置。这样在节点里换模型只影响这条会话，
	// 不改工作流本身（下一次运行仍按画布配置）。
	model, effort, modeID := nodeTurnConfig(nodeSess, st.Node)
	var reqOpts []service.ChatRequestOption
	if promptMsgID > 0 {
		reqOpts = append(reqOpts, service.WithCurrentMessageID(promptMsgID))
	}
	req := service.BuildChatRequest(st.Prompt, nodeSess, st.ProjectPath, backend, agentID,
		model, effort, modeID, fileDir, false, reqOpts...)
	// 同一次执行被接着跑（回答提问 / 服务重启后继续）时必须 resume 上一条后端会话，
	// 否则模型丢了它刚问过的问题。节点会话现在自己存消息，但它的「有没有历史」
	// 仍然以 external_session_id 为准（连接语义），所以这条修正照旧要做。
	service.ApplyNodeResumeOverrides(&req, nodeSess, agentID)

	// **消息落在节点会话自己身上**（PersistSessionID = nodeSess），事件仍广播在
	// 运行会话上（TimelineSessionID）：运行总览屏订阅的是运行会话，一边看一边
	// 就能收到流；而刷新之后，消息是从节点会话里读出来的（总览做跨会话聚合）。
	res := service.RunTurn(service.TurnSpec{
		Ctx:                    turnCtx,
		Mode:                   mode,
		ProjectPath:            st.ProjectPath,
		BackendName:            backend,
		SessionID:              nodeSess,
		AgentID:                agentID,
		TimelineSessionID:      st.RunSessionID,
		PersistSessionID:       nodeSess,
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
	// 无人值守（非交互）时没人能答：模型若仍写了 ask 卡片，不把这一轮当成功。
	// 用一句「别问了，按最合理假设继续」敦促它重跑，直到它不再提问。
	if !st.Interactive && res.MsgID > 0 && messageHasAskCard(nodeSess, res.MsgID) {
		return e.retryAfterAskUnattended(ctx, st, nodeSess, res.MsgID)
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
	// 产出取这条消息在节点会话里的正文。
	out := assistantOutput(nodeSess, res.MsgID)
	// 路由块从正文里解析并删掉（气泡里不该出现引擎标记）。
	return e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: clipText(out, maxStepChars*2), MsgID: res.MsgID})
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

// messageHasAskCard 报告一条助手消息里有没有「问用户」的 ask 卡片块。
//
// 无人值守时执行器不把 ask 卡识别成 Asked（Mode 不是交互），但模型仍可能写出
// 卡片。读库里的块判断，不看模型说了什么。
func messageHasAskCard(sessionID string, msgID int64) bool {
	if msgID <= 0 {
		return false
	}
	var content string
	err := readDB().QueryRow(
		`SELECT content FROM chat_history WHERE id = ? AND session_id = ?`,
		msgID, sessionID,
	).Scan(&content)
	if err != nil {
		return false
	}
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return false
	}
	for _, b := range blocks {
		if b.ParentToolCallID == "" && b.Type == "card" && b.Name == "ask" {
			return true
		}
	}
	return false
}

// unattendedNudge 是无人值守里模型提问后的敦促语（与群聊无人值守同一口径）。
const unattendedNudge = "当前是无人值守模式，没有人能回答你的问题。" +
	"请不要向用户提问、不要等待确认，按最合理的假设直接继续完成任务，并在产出里说明你的假设。"

// retryAfterAskUnattended 在无人值守下模型提问后敦促它继续：同一节点会话里再跑
// 一轮，发一句「别问了，自己定」。最多重试 maxUnattendedAskNudges 次，避免模型
// 反复提问把节点转成死循环（到顶就按这一轮的正文当产出）。
const maxUnattendedAskNudges = 2

func (e *engine) retryAfterAskUnattended(ctx context.Context, st nodeStart, nodeSess string, lastMsgID int64) nodeOutcome {
	for i := 0; i < maxUnattendedAskNudges; i++ {
		req := service.BuildChatRequest(unattendedNudge, nodeSess, st.ProjectPath, backendForAgent(st.Node.AgentID),
			st.Node.AgentID, st.Node.Model, st.Node.ThinkingEffort, st.Node.ModeID, service.ResolveFileDir(st.ProjectPath), false)
		service.ApplyNodeResumeOverrides(&req, nodeSess, st.Node.AgentID)
		res := service.RunTurn(service.TurnSpec{
			Ctx:                    ctx,
			Mode:                   service.ModeScheduled,
			ProjectPath:            st.ProjectPath,
			BackendName:            backendForAgent(st.Node.AgentID),
			SessionID:              nodeSess,
			AgentID:                st.Node.AgentID,
			TimelineSessionID:      st.RunSessionID,
			PersistSessionID:       nodeSess,
			SpeakerID:              nodeSess,
			SuppressRecommendation: true,
			DrainOnFinalize:        true,
			ChatReq:                req,
			FileDir:                service.ResolveFileDir(st.ProjectPath),
		})
		emitNodeFinalize(st.RunSessionID, res.MsgID)
		e.recordNodeMessage(st.RunNodeID, st.ExecSeq, res.MsgID)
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
		if res.MsgID > 0 && !messageHasAskCard(nodeSess, res.MsgID) {
			out := assistantOutput(nodeSess, res.MsgID)
			return e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: clipText(out, maxStepChars*2), MsgID: res.MsgID})
		}
		lastMsgID = res.MsgID
	}
	// 敦促到顶还在问：按最后一条正文当产出，不把节点卡死。
	out := assistantOutput(nodeSess, lastMsgID)
	return e.cleanNodeOutput(nodeOutcome{Status: NodeSucceeded, Output: clipText(out, maxStepChars*2), MsgID: lastMsgID})
}

// assistantOutput 读一条助手消息的正文（节点会话里那条）。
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

// nodeTurnConfig 解析这一轮节点会话实际要用的模型 / 思考深度 / 模式。
//
// 顺序：**会话里用户改过的值**（chat_sessions.model 与 context_state 的
// thinkingEffort / mode）优先，空则回落到画布上该节点的配置。用户改的是
// 「这条会话」不是「这个节点」——不动工作流本身，下一次运行照旧读画布。
func nodeTurnConfig(nodeSess string, n Node) (model, effort, modeID string) {
	model, effort, modeID = n.Model, n.ThinkingEffort, n.ModeID
	if v := service.GetSessionModel(nodeSess); v != "" {
		model = v
	}
	if v, _, ok := service.UserThinkingEffortPick(nodeSess); ok && v != "" {
		effort = v
	}
	if v := service.GetSessionModeID(nodeSess); v != "" {
		modeID = v
	}
	return model, effort, modeID
}
