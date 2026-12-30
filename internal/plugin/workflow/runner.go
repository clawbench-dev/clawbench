package workflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// runner.go 执行单个节点（规格 9.3）。节点只有专家一种：
//
//   - 建（或复用）隐藏的节点会话 → 登记运行态 → RunTurn（TimelineSessionID=运行会话）
//     → 每节点发 stream_finalize。一个节点在一次运行里只建一条节点会话
//     （见 docs/plans/2026-12-23-workflow-node-single-session-design.md）。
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
	// ProjectPath 是项目目录（智能体的工作目录）。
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
	// AskAllowed 表示这个节点这一轮「允许提问」（交互式运行 AND 节点开关打开）。
	// 与 Interactive 分开：Interactive 决定执行模式，节点开关只决定提问算不算等待。
	AskAllowed bool
	// Unattended 表示这次运行是无人值守：模型没写交接卡时引擎会自动催它写。
	Unattended bool
	// HandoffRepair 表示这一轮是「重新生成交接卡」的修复回合：只让模型基于已有
	// 结果补交合法交接卡，不重跑任务；仍写不出来就保持失败，不再等用户回答。
	HandoffRepair bool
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
	// Handoff 是这一轮 AI 交出的交接卡（nil = 没写交接卡）。
	Handoff *handoffInfo
	// FailureKind 是失败分类（业务 / 协议输出 / 交接卡解析）。
	FailureKind NodeFailureKind
}

// runAgentNode 执行智能体节点。
//
//nolint:gocyclo // 建会话 → 领执行权 → 跑一轮 → 映射结局，顺序流程；拆分会让多段 defer/上下文传递变形
func (e *engine) runAgentNode(ctx context.Context, st nodeStart) nodeOutcome { //nolint:gocognit // 节点执行的多条分支（提问/交接/重试）是一条线性流程
	agentID := st.Node.AgentID
	backend := backendForAgent(agentID)
	if backend == "" {
		return nodeOutcome{Status: NodeFailed, Error: "专家不存在：" + agentID, FailureKind: FailureKindBusiness}
	}

	// 一次执行 = 一条节点会话：只有「回答提问后续跑」「服务重启后继续」这两种
	// 同一次执行的延续才沿用上一条（st.NodeSessionID 由 decideLaunch 给出）；
	// 首次、循环回边、自动失败重试都是全新的一次执行，新开一条会话、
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
			return nodeOutcome{Status: NodeFailed, Error: "创建节点会话失败：" + err.Error(), FailureKind: FailureKindBusiness}
		}
		created = true
	}
	if created {
		// 节点会话是「群成员行」那种形态：显示名走 agent_name。
		if serr := service.SetMemberAgentName(nodeSess, st.Node.Name); serr != nil {
			slog.Warn("workflow: set node session name failed", "session", nodeSess, "err", serr)
		}
		// 画布上这一步配的思考深度 / 模式也记进这条会话：会话得自己说清自己
		// 是什么配置，节点视图的信息条与设置抽屉读的就是它（模型已由
		// CreateSessionWithLockedTitle 写进 model 列）。跑的时候本来就优先读
		// 会话里的值（见 nodeTurnConfig），所以这里只是让读取侧看得见。
		// 档位记下它是在哪个模型下选的（st.Node.Model）：切模型后旧档位不该
		// 继续生效，这条绑定规则与单聊同一份（ResolveSessionTurnConfig）。
		if st.Node.ThinkingEffort != "" {
			service.PersistThinkingEffortPick(nodeSess, st.Node.ThinkingEffort, st.Node.Model)
		}
		if st.Node.ModeID != "" {
			service.PersistModePick(nodeSess, st.Node.ModeID)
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
		return nodeOutcome{Status: NodeFailed, Error: "节点会话正忙，拒绝并发执行", FailureKind: FailureKindBusiness}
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
	// 返回的消息 id 交给 BuildChatRequest，内置专家重放历史时就不会把这句话
	// 再发一遍给模型。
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
		Ctx:               turnCtx,
		Mode:              mode,
		ProjectPath:       st.ProjectPath,
		BackendName:       backend,
		SessionID:         nodeSess,
		AgentID:           agentID,
		TimelineSessionID: st.RunSessionID,
		PersistSessionID:  nodeSess,
		SpeakerID:         nodeSess,
		// 推荐回复按「与单聊一致」放开：节点会话就是一条普通会话，回复之后
		// 生成一句下一步建议（事件按节点会话 id 广播，节点视图才看得到）。
		DrainOnFinalize: true,
		ChatReq:         req,
		FileDir:         fileDir,
	})

	// 这个节点的气泡到此为止：发 stream_finalize 只收这个气泡，不结束整条运行。
	emitNodeFinalize(st.RunSessionID, res.MsgID)
	e.recordNodeMessage(st.RunNodeID, st.ExecSeq, res.MsgID)

	// 停在提问上：不写产出、不推进。只在允许提问时才算等待。
	if res.Asked && st.AskAllowed {
		return nodeOutcome{Status: NodeWaitingInput, MsgID: res.MsgID, Asked: true}
	}
	// 不能提问（无人值守，或节点「允许提问」关着）时没人能答：模型若仍写了
	// ask 卡片，不把这一轮当成功。用一句「别问了，按最合理假设继续」敦促它
	// 重跑，直到它不再提问。
	if res.MsgID > 0 && messageHasAskCard(nodeSess, res.MsgID) {
		return e.retryAfterAskDisallowed(turnCtx, st, nodeSess, res.MsgID)
	}
	if res.Err != "" {
		return nodeOutcome{Status: NodeFailed, Error: res.Err, MsgID: res.MsgID, FailureKind: FailureKindBusiness}
	}
	if res.CancelReason != "" {
		return nodeOutcome{Status: NodeFailed, Error: reasonCancelled, MsgID: res.MsgID, FailureKind: FailureKindBusiness}
	}
	if !res.ReceivedTerminal {
		return nodeOutcome{Status: NodeFailed, Error: "专家进程异常结束（没有收到终止事件）", MsgID: res.MsgID, FailureKind: FailureKindProtocol}
	}
	if res.AbnormalReason != "" {
		return nodeOutcome{Status: NodeFailed, Error: res.AbnormalReason, MsgID: res.MsgID, FailureKind: FailureKindProtocol}
	}
	// 这一轮交出的交接卡（AI 写在回复里的 handoff 卡片块）。
	h, pf := handoffFromMessageDetailed(nodeSess, res.MsgID)
	if h == nil && st.Unattended {
		// 无人值守：没写交接卡 / 写了但解析失败都自动催它写（带上原因），
		// 直到写出来（上限 maxHandoffNudges），到顶仍没有就判这一步失败。
		// 催卡轮次受节点超时约束（turnCtx）。
		reason := ""
		if pf != nil {
			reason = pf.Reason
		}
		return e.nudgeHandoff(turnCtx, st, nodeSess, res.MsgID, reason)
	}
	if h == nil && pf != nil {
		// 交互式下「写了但写坏」是协议失败，不能伪装成等用户回答。
		return handoffParseFailedOutcome(nodeSess, res.MsgID, pf)
	}
	if h == nil && st.HandoffRepair {
		// 修复回合仍没交出卡：保持失败并给出原因（可再次点重新生成）。
		return handoffRepairMissingOutcome(nodeSess, res.MsgID)
	}
	// 产出：有交接卡就是卡里的交接内容；交互式下没写交接卡时正文只作兜底
	// （节点会停在「等你回答」等用户继续说，见 finishNode）。
	out := ""
	if h != nil {
		out = h.Content
	} else {
		out = clipText(assistantOutput(nodeSess, res.MsgID), maxStepChars*2)
	}
	return nodeOutcome{Status: NodeSucceeded, Output: out, MsgID: res.MsgID, Handoff: h}
}

// handoffParseFailedOutcome 把「交接卡解析失败」落成节点失败：错误只写原因，
// 原始回复正文留在 output 里供排查（不会当成可交互卡片）。
func handoffParseFailedOutcome(sessionID string, msgID int64, pf *handoffParseFailure) nodeOutcome {
	out := clipText(assistantOutput(sessionID, msgID), maxStepChars*2)
	return nodeOutcome{
		Status:      NodeFailed,
		Output:      out,
		Error:       "交接卡解析失败：" + pf.Reason,
		MsgID:       msgID,
		FailureKind: FailureKindHandoffParse,
	}
}

// handoffRepairMissingOutcome 是修复回合仍没有交出交接卡时的失败结局。
func handoffRepairMissingOutcome(sessionID string, msgID int64) nodeOutcome {
	out := clipText(assistantOutput(sessionID, msgID), maxStepChars*2)
	return nodeOutcome{
		Status:      NodeFailed,
		Output:      out,
		Error:       "交接卡解析失败：重新生成后仍没有写出交接卡",
		MsgID:       msgID,
		FailureKind: FailureKindHandoffParse,
	}
}

// maxHandoffNudges 是无人值守下催模型写交接卡的次数上限（高上限：直到它写出来；
// 到顶仍没有就判这一步失败，不卡死也不无限烧 token）。
const maxHandoffNudges = 10

// nudgeHandoff 在无人值守下模型没写交接卡时，同一节点会话里发一条系统消息告诉它
// 怎么出这张卡，再跑一轮；最多 maxHandoffNudges 次，到顶仍没有就判失败。
// reason 非空表示上一轮是「写了但解析失败」，催卡说明带上具体原因。
func (e *engine) nudgeHandoff(ctx context.Context, st nodeStart, nodeSess string, lastMsgID int64, reason string) nodeOutcome {
	fileDir := service.ResolveFileDir(st.ProjectPath)
	nudgeReason := reason
	lastParseReason := reason
	for range maxHandoffNudges {
		nudge := handoffNudgeText()
		if nudgeReason != "" {
			nudge = handoffRepairNudgeText(nudgeReason)
		}
		promptMsgID := emitNodeUser(st.ProjectPath, st.RunSessionID, nodeSess, nudge)
		// 与节点轮同一条规则：用户在节点会话里改过的模型 / 思考深度 / 模式优先。
		modelID, effort, modeID := nodeTurnConfig(nodeSess, st.Node)
		var reqOpts []service.ChatRequestOption
		if promptMsgID > 0 {
			reqOpts = append(reqOpts, service.WithCurrentMessageID(promptMsgID))
		}
		req := service.BuildChatRequest(nudge, nodeSess, st.ProjectPath, backendForAgent(st.Node.AgentID),
			st.Node.AgentID, modelID, effort, modeID, fileDir, false, reqOpts...)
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
			FileDir:                fileDir,
		})
		emitNodeFinalize(st.RunSessionID, res.MsgID)
		e.recordNodeMessage(st.RunNodeID, st.ExecSeq, res.MsgID)
		if res.Err != "" {
			return nodeOutcome{Status: NodeFailed, Error: res.Err, MsgID: res.MsgID, FailureKind: FailureKindBusiness}
		}
		if res.CancelReason != "" {
			return nodeOutcome{Status: NodeFailed, Error: reasonCancelled, MsgID: res.MsgID, FailureKind: FailureKindBusiness}
		}
		if !res.ReceivedTerminal {
			return nodeOutcome{Status: NodeFailed, Error: "专家进程异常结束（没有收到终止事件）", MsgID: res.MsgID, FailureKind: FailureKindProtocol}
		}
		if res.AbnormalReason != "" {
			return nodeOutcome{Status: NodeFailed, Error: res.AbnormalReason, MsgID: res.MsgID, FailureKind: FailureKindProtocol}
		}
		h, pf := handoffFromMessageDetailed(nodeSess, res.MsgID)
		if h != nil {
			return nodeOutcome{Status: NodeSucceeded, Output: h.Content, MsgID: res.MsgID, Handoff: h}
		}
		if pf != nil {
			nudgeReason = pf.Reason
			lastParseReason = pf.Reason
		} else {
			nudgeReason = ""
		}
		lastMsgID = res.MsgID
	}
	// 催到上限仍不写交接卡 / 一直写坏：判这一步失败（用户口径：判这一步失败），
	// 并在会话里留一条系统说明。
	msg := "模型没有写出交接卡（已催促 " + strconv.Itoa(maxHandoffNudges) + " 次）"
	kind := FailureKindBusiness
	if lastParseReason != "" {
		msg = "交接卡解析失败（已催促 " + strconv.Itoa(maxHandoffNudges) + " 次）：" + lastParseReason
		kind = FailureKindHandoffParse
	}
	emitSystem(st.ProjectPath, st.RunSessionID, msg)
	return nodeOutcome{Status: NodeFailed, Error: msg, MsgID: lastMsgID, FailureKind: kind}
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

// retryAfterAskDisallowed 在不能提问时（无人值守，或节点「允许提问」关着）
// 模型仍然提问后敦促它继续：同一节点会话里再跑一轮，发一句「别问了，自己定」。
// 最多重试 maxAskNudges 次，避免模型反复提问把节点转成死循环（到顶就按这一轮
// 的正文当产出）。
const maxAskNudges = 2

func (e *engine) retryAfterAskDisallowed(ctx context.Context, st nodeStart, nodeSess string, lastMsgID int64) nodeOutcome {
	for range maxAskNudges {
		req := service.BuildChatRequest(service.UnattendedNudge, nodeSess, st.ProjectPath, backendForAgent(st.Node.AgentID),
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
			return nodeOutcome{Status: NodeFailed, Error: res.Err, MsgID: res.MsgID, FailureKind: FailureKindBusiness}
		}
		if res.CancelReason != "" {
			return nodeOutcome{Status: NodeFailed, Error: reasonCancelled, MsgID: res.MsgID, FailureKind: FailureKindBusiness}
		}
		if !res.ReceivedTerminal {
			return nodeOutcome{Status: NodeFailed, Error: "专家进程异常结束（没有收到终止事件）", MsgID: res.MsgID, FailureKind: FailureKindProtocol}
		}
		if res.AbnormalReason != "" {
			return nodeOutcome{Status: NodeFailed, Error: res.AbnormalReason, MsgID: res.MsgID, FailureKind: FailureKindProtocol}
		}
		if res.MsgID > 0 && !messageHasAskCard(nodeSess, res.MsgID) {
			return e.outcomeFromMessage(ctx, st, nodeSess, res.MsgID)
		}
		lastMsgID = res.MsgID
	}
	// 敦促到顶还在问：按最后一条正文当产出，不把节点卡死（无人值守仍要交接卡）。
	return e.outcomeFromMessage(ctx, st, nodeSess, lastMsgID)
}

// outcomeFromMessage 从一条已落库的助手消息收出节点结局：有交接卡就用卡里的
// 交接内容与 routes；没有就是整段正文。无人值守下没交接卡照样要催（与正常
// 路径同一口径：催到上限判失败），不能因为「先被敦促过别提问」就绕过去。
func (e *engine) outcomeFromMessage(ctx context.Context, st nodeStart, nodeSess string, msgID int64) nodeOutcome {
	h, pf := handoffFromMessageDetailed(nodeSess, msgID)
	if h != nil {
		return nodeOutcome{Status: NodeSucceeded, Output: h.Content, MsgID: msgID, Handoff: h}
	}
	if st.Unattended {
		reason := ""
		if pf != nil {
			reason = pf.Reason
		}
		return e.nudgeHandoff(ctx, st, nodeSess, msgID, reason)
	}
	if pf != nil {
		return handoffParseFailedOutcome(nodeSess, msgID, pf)
	}
	if st.HandoffRepair {
		return handoffRepairMissingOutcome(nodeSess, msgID)
	}
	out := clipText(assistantOutput(nodeSess, msgID), maxStepChars*2)
	return nodeOutcome{Status: NodeSucceeded, Output: out, MsgID: msgID}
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
//
// 档位带着它是在哪个模型下选的：换过模型之后旧档位不成立（新模型未必提供这一档），
// 这条规则与单聊同一份（见 resolveTurnSelection）。这里是显式 override 传下去，
// 那边的绑定判断对显式值不生效，所以必须在取的时候就判掉。
func nodeTurnConfig(nodeSess string, n Node) (model, effort, modeID string) {
	model, effort, modeID = n.Model, n.ThinkingEffort, n.ModeID
	if v := service.GetSessionModel(nodeSess); v != "" {
		model = v
	}
	if v, pickModel, ok := service.UserThinkingEffortPick(nodeSess); ok && v != "" && (pickModel == "" || pickModel == model) {
		effort = v
	}
	if v := service.GetSessionModeID(nodeSess); v != "" {
		modeID = v
	}
	return model, effort, modeID
}
