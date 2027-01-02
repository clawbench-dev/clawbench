package workflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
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
	// AutoApprove 表示本流程开了「自动同意审批」：节点会话创建后打开 auto_approve。
	AutoApprove bool
	// TimeoutSec 是这一轮的单步超时（秒）：节点填了用节点的，没填用流程默认
	// （Graph.DefaultTimeoutSec），再没填 1800。
	TimeoutSec int
}

// effectiveNodeTimeoutSec 取这一轮的单步超时：引擎算好的 st.TimeoutSec 优先，
// 测试直接构造 nodeStart（没填 TimeoutSec）时退回节点自己的值，再没填 1800。
func effectiveNodeTimeoutSec(st nodeStart) int {
	if st.TimeoutSec > 0 {
		return st.TimeoutSec
	}
	if st.Node.TimeoutSec > 0 {
		return st.Node.TimeoutSec
	}
	return DefaultTimeoutSec
}

// nodeOutcome 是一次节点执行的结局。
//
// 节点只有两种结局：NodeSucceeded（交出交接卡并提交）与 NodePaused（其余一切
// 情况，原因写在 Error 里）。没有「失败」。
type nodeOutcome struct {
	Status NodeStatus
	Output string
	// Error 是 paused 的原因（见 reason* 常量），决定界面显示什么、点「继续」发哪句话。
	Error  string
	MsgID  int64
	Routes []string
	// Asked 表示这一轮里模型提了问（提问卡片），仅 nodeOutcome 内部使用。
	Asked bool
	// Handoff 是这一轮 AI 交出的交接卡（nil = 没写交接卡）。
	Handoff *handoffInfo
}

// 暂停原因（写进 workflow_run_nodes.error）。原因是**代码**（界面按当前语言
// 翻译，见 web/src/utils/workflowPauseReason.ts），带细节的写成「代码:细节」。
// 原因决定两件事：状态条写什么、点「继续」时引擎发哪句话（见 resumeReasonForPause）。
const (
	reasonStoppedByUser  = "stopped_by_user"
	reasonTimeout        = "timeout"
	reasonProcessExit    = "process_exit"
	reasonRestart        = "restart"
	reasonAsked          = "asked"
	reasonHandoffConfirm = "handoff_confirm"
	reasonNoHandoff      = "no_handoff"
	reasonHandoffParse   = "handoff_parse"
	reasonNoEdge         = "no_edge"
	reasonNoAgent        = "no_agent"
	reasonCancelled      = "cancelled"
	reasonWaitTimeout    = "wait_timeout"
	reasonRunTimeout     = "run_timeout"
	reasonNodeBusy       = "node_busy"
	reasonSessionCreate  = "session_create_failed"
	reasonRecordFailed   = "record_failed"
	reasonPromptVar      = "prompt_var_missing"
	reasonBackendFailed  = "backend_failed"
	reasonLoopLimit      = "loop_limit"
	reasonStuck          = "stuck"
)

// cancelReasonForTurn 把「这一轮被取消」的原因翻成节点暂停原因：服务正在
// 关闭时算重启打断（reasonRestart），其余是用户点了终止（reasonStoppedByUser）。
func cancelReasonForTurn() string {
	if service.IsShuttingDown() {
		return reasonRestart
	}
	return reasonStoppedByUser
}

// reasonFromTurnErr 把一轮 RunTurn 的 Err 归成暂停原因：超时归 timeout，
// 其余带原文当细节（原文可能来自后端，仅作说明）。
func reasonFromTurnErr(errMsg string) string {
	if strings.Contains(strings.ToLower(errMsg), "timed out") {
		return reasonTimeout
	}
	return withDetail(reasonBackendFailed, errMsg)
}

// withDetail 拼「原因代码:细节」。
func withDetail(code, detail string) string {
	if detail == "" {
		return code
	}
	return code + ":" + detail
}

// splitReason 把「原因代码:细节」拆开（没有细节时 detail 为空）。
func splitReason(reason string) (code, detail string) {
	if i := strings.IndexByte(reason, ':'); i >= 0 {
		return reason[:i], reason[i+1:]
	}
	return reason, ""
}

// handoffParseReason 把交接卡解析失败的细节代码拼成 error 列的值。
func handoffParseReason(detail string) string {
	return withDetail(reasonHandoffParse, detail)
}

// noAgentReason 拼「专家不存在」的原因（带 id）。
func noAgentReason(agentID string) string {
	return withDetail(reasonNoAgent, agentID)
}

// pauseReasonMessage 把原因代码翻成中文短句：只给写进会话的系统消息用
// （界面上的暂停原因由前端按当前语言翻译）。
func pauseReasonMessage(reason string) string { //nolint:gocyclo // 原因代码到中文短句的穷举映射，拆开反而看不出全貌
	code, detail := splitReason(reason)
	switch code {
	case reasonStoppedByUser:
		return "已暂停（你点的）"
	case reasonTimeout:
		return "超时"
	case reasonProcessExit:
		return "进程异常退出"
	case reasonRestart:
		return "服务重启打断"
	case reasonAsked:
		return "等你回答"
	case reasonHandoffConfirm:
		return "等你确认交接"
	case reasonNoHandoff:
		return "还没写出交接卡"
	case reasonHandoffParse:
		return "交接卡格式不对：" + handoffParseDetailText(detail)
	case reasonNoEdge:
		return "交出的走向没有命中任何连线"
	case reasonNoAgent:
		return "专家不存在：" + detail + "（改图或补专家）"
	case reasonCancelled:
		return "已取消"
	case reasonWaitTimeout:
		return "等待超时，无人应答"
	case reasonRunTimeout:
		return "运行超时"
	case reasonLoopLimit:
		return "超过循环上限：" + detail
	case reasonStuck:
		return "调度卡住：没有任何节点可以推进"
	case reasonNodeBusy:
		return "节点会话正忙，拒绝并发执行"
	case reasonSessionCreate:
		return "创建节点会话失败：" + detail
	case reasonRecordFailed:
		return "写节点记录失败：" + detail
	case reasonPromptVar:
		return "提示词引用了不存在的节点：" + detail
	case reasonBackendFailed:
		return "智能体出错：" + detail
	default:
		return reason
	}
}

// runAgentNode 执行智能体节点。
//
//nolint:gocyclo // 建会话 → 领执行权 → 跑一轮 → 映射结局，顺序流程；拆分会让多段 defer/上下文传递变形
func (e *engine) runAgentNode(ctx context.Context, st nodeStart) nodeOutcome { //nolint:gocognit // 节点执行的多条分支（提问/交接/重试）是一条线性流程
	agentID := st.Node.AgentID
	backend := backendForAgent(agentID)
	if backend == "" {
		return nodeOutcome{Status: NodePaused, Error: noAgentReason(agentID)}
	}

	// 一次执行 = 一条节点会话：只有「回答提问后续跑」「服务重启后继续」这两种
	// 同一次执行的延续才沿用上一条（st.NodeSessionID 由 decideLaunch 给出）；
	// 首次、循环回边都是全新的一次执行，新开一条会话、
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
			return nodeOutcome{Status: NodePaused, Error: withDetail(reasonSessionCreate, err.Error())}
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
	// 节点会话必须能被取消：没有登记执行，CancelSession 是空操作
	// （session_runtime.go：没有 runner 就没有可中断的执行）。
	// 先领执行权、再把会话 id 写进节点行：反过来的话，那一小段里用户点
	// 「终止」（StopNode 按行上的 session_id 调 CancelSession）会命中一条
	// 还没有 runner 的会话，CancelSession 静默返回、这一轮照跑到底。
	turnCtx, cancel := context.WithTimeout(ctx, time.Duration(effectiveNodeTimeoutSec(st))*time.Second)
	defer cancel()

	claimed, created := service.TryClaimSessionRun(nodeSess)
	if !created {
		// 同一节点会话有人正在跑：拒绝并发（同一节点同一运行只一条会话，
		// 正常情况下不会撞；撞上说明上一次执行还没收尾）。
		return nodeOutcome{Status: NodePaused, Error: reasonNodeBusy}
	}
	defer service.FinishClaimedSessionRun(claimed, nodeSess)
	// CancelSession 取消的是「认领出来的那个 ctx」（runner.cancel）；这一轮真正
	// 跑的 turnCtx 挂在引擎 ctx 上。不把两者接起来的话，在「认领之后、RunTurn
	// 登记这一轮的取消句柄之前」点终止，取消会落空、这一轮照跑到底（用户看到
	// 点了终止没反应，测试里表现为 run 迟迟不落 paused）。
	stopOnClaim := context.AfterFunc(claimed, cancel)
	defer stopOnClaim()

	if uerr := setRunNodeSession(st.RunNodeID, st.ExecSeq, nodeSess, 0); uerr != nil {
		slog.Warn("workflow: record node session failed", "node_row", st.RunNodeID, "err", uerr)
	}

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
		return nodeOutcome{Status: NodePaused, Error: reasonAsked, MsgID: res.MsgID, Asked: true}
	}
	// 不能提问（无人值守，或节点「允许提问」关着）时没人能答：模型若仍写了
	// ask 卡片，不把这一轮当成功。用一句「别问了，按最合理假设继续」敦促它
	// 重跑，直到它不再提问。
	if res.MsgID > 0 && messageHasAskCard(nodeSess, res.MsgID) {
		return e.retryAfterAskDisallowed(turnCtx, st, nodeSess, res.MsgID)
	}
	if res.CancelReason != "" {
		// 用户点了终止（或运行被暂停）：单节点暂停，原因「已暂停（你点的）」；
		// 服务正在关闭（重启打断）时原因写「服务重启中断」。
		return nodeOutcome{Status: NodePaused, Error: cancelReasonForTurn(), MsgID: res.MsgID}
	}
	if turnCtx.Err() == context.DeadlineExceeded {
		return nodeOutcome{Status: NodePaused, Error: reasonTimeout, MsgID: res.MsgID}
	}
	if res.Err != "" {
		return nodeOutcome{Status: NodePaused, Error: reasonFromTurnErr(res.Err), MsgID: res.MsgID}
	}
	if !res.ReceivedTerminal || res.AbnormalReason != "" {
		return nodeOutcome{Status: NodePaused, Error: reasonProcessExit, MsgID: res.MsgID}
	}
	// 这一轮交出的交接卡（AI 写在回复里的 handoff 卡片块）。
	h, pf := handoffFromMessageDetailed(nodeSess, res.MsgID)
	if h == nil && st.Unattended {
		// 无人值守：没写交接卡 / 写了但解析失败都自动催它写（带上原因），
		// 直到写出来（上限 maxHandoffNudges），到顶仍没有就留「已暂停」。
		// 催卡轮次受节点超时约束（turnCtx）。
		return e.nudgeHandoff(turnCtx, st, nodeSess, res.MsgID, pf, false)
	}
	if h == nil && pf != nil {
		// 交互式下「写了但写坏」：留「已暂停」并写原因（格式不对）。
		return handoffParseFailedOutcome(nodeSess, res.MsgID, pf)
	}
	// 产出：有交接卡就是卡里的交接内容；交互式下没写交接卡时正文只作兜底
	// （节点停在「已暂停 · 还没写出交接卡」等用户继续说，见 finishNode）。
	out := ""
	if h != nil {
		out = h.Content
	} else {
		out = clipText(assistantOutput(nodeSess, res.MsgID), maxStepChars*2)
	}
	if h == nil {
		return nodeOutcome{Status: NodePaused, Output: out, Error: reasonNoHandoff, MsgID: res.MsgID}
	}
	// 无人值守下走向一条都没命中（又没有无条件边）：催它重选，不直接暂停。
	if st.Unattended && e.routeMissed(st.Node.ID, h.Routes) {
		return e.nudgeHandoff(turnCtx, st, nodeSess, res.MsgID, nil, true)
	}
	return nodeOutcome{Status: NodeSucceeded, Output: out, MsgID: res.MsgID, Handoff: h}
}

// handoffParseFailedOutcome 把「交接卡解析失败」落成节点暂停：原因写「交接卡
// 格式不对：<原因>」，原始回复正文留在 output 里供排查（不会当成可交互卡片）。
func handoffParseFailedOutcome(sessionID string, msgID int64, pf *handoffParseFailure) nodeOutcome {
	out := clipText(assistantOutput(sessionID, msgID), maxStepChars*2)
	return nodeOutcome{
		Status: NodePaused,
		Output: out,
		Error:  handoffParseReason(pf.Code),
		MsgID:  msgID,
	}
}

// maxHandoffNudges 是无人值守下催模型写交接卡的次数上限（高上限：直到它写出来；
// 到顶仍没有就判这一步失败，不卡死也不无限烧 token）。
const maxHandoffNudges = 10

// nudgeHandoff 在无人值守下模型没写交接卡时，同一节点会话里发一条系统消息告诉它
// 怎么出这张卡，再跑一轮；最多 maxHandoffNudges 次，到顶仍没有就留「已暂停」。
// pf 非空表示上一轮是「写了但解析失败」，催卡说明带上具体原因。
// routeMiss 表示上一轮交出了卡但 routes 一条都没命中（又没有无条件边），催它重选走向。
func (e *engine) nudgeHandoff(ctx context.Context, st nodeStart, nodeSess string, lastMsgID int64, pf *handoffParseFailure, routeMiss bool) nodeOutcome {
	fileDir := service.ResolveFileDir(st.ProjectPath)
	nudgeReason := ""
	lastParse := pf
	if pf != nil {
		nudgeReason = pf.Reason
	}
	spec := e.routeLabels(st.Node.ID)
	var lastHandoff *handoffInfo
	for range maxHandoffNudges {
		var nudge string
		switch {
		case routeMiss:
			nudge = handoffRouteNudgeText(spec)
		case nudgeReason != "":
			nudge = handoffRepairNudgeText(nudgeReason)
		default:
			nudge = handoffNudgeText()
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
		if res.CancelReason != "" {
			return nodeOutcome{Status: NodePaused, Error: cancelReasonForTurn(), MsgID: res.MsgID}
		}
		if res.Err != "" {
			return nodeOutcome{Status: NodePaused, Error: reasonFromTurnErr(res.Err), MsgID: res.MsgID}
		}
		if !res.ReceivedTerminal || res.AbnormalReason != "" {
			return nodeOutcome{Status: NodePaused, Error: reasonProcessExit, MsgID: res.MsgID}
		}
		h, npf := handoffFromMessageDetailed(nodeSess, res.MsgID)
		if h != nil {
			if e.routeMissed(st.Node.ID, h.Routes) {
				// 走向一条都没命中（又没有无条件边）：不直接暂停，催它重选一条。
				routeMiss = true
				nudgeReason = ""
				lastParse = nil
				lastHandoff = h
				lastMsgID = res.MsgID
				continue
			}
			return nodeOutcome{Status: NodeSucceeded, Output: h.Content, MsgID: res.MsgID, Handoff: h}
		}
		routeMiss = false
		if npf != nil {
			nudgeReason = npf.Reason
			lastParse = npf
		} else {
			nudgeReason = ""
		}
		lastMsgID = res.MsgID
	}
	// 催到上限仍不写交接卡 / 一直写坏 / 走向始终没命中：留「已暂停」并写原因（由
	// 定时运行的等待超时兜底收尾），并在会话里留一条系统说明。走向没命中时把最后
	// 那张卡照常交回去，由引擎按「交出的走向未命中任何连线」落暂停。
	msg := "模型没有写出交接卡（已催促 " + strconv.Itoa(maxHandoffNudges) + " 次）"
	pauseReason := reasonNoHandoff
	if routeMiss {
		msg = "交出的走向没有命中任何连线（已催促 " + strconv.Itoa(maxHandoffNudges) + " 次）"
		emitSystem(st.ProjectPath, st.RunSessionID, msg)
		if lastHandoff != nil {
			return nodeOutcome{Status: NodeSucceeded, Output: lastHandoff.Content, MsgID: lastMsgID, Handoff: lastHandoff}
		}
		return nodeOutcome{Status: NodePaused, Error: reasonNoEdge, MsgID: lastMsgID}
	}
	if lastParse != nil {
		msg = "交接卡格式不对（已催促 " + strconv.Itoa(maxHandoffNudges) + " 次）：" + lastParse.Reason
		pauseReason = handoffParseReason(lastParse.Code)
	}
	emitSystem(st.ProjectPath, st.RunSessionID, msg)
	return nodeOutcome{Status: NodePaused, Error: pauseReason, MsgID: lastMsgID}
}

// routeMissed 报告这张交接卡的 routes 在本节点的出边里一条都没命中（又没有
// 无条件边兜底）：引擎会把它落成「已暂停 · 交出的走向未命中任何连线」。
func (e *engine) routeMissed(nodeID string, routes []string) bool {
	_, gerr := evaluateEdges(e.idx, nodeID, edgeSignal{routes: filterHandoffRoutes(e.routeLabels(nodeID), routes)})
	return gerr != nil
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
		if res.CancelReason != "" {
			return nodeOutcome{Status: NodePaused, Error: cancelReasonForTurn(), MsgID: res.MsgID}
		}
		if res.Err != "" {
			return nodeOutcome{Status: NodePaused, Error: reasonFromTurnErr(res.Err), MsgID: res.MsgID}
		}
		if !res.ReceivedTerminal || res.AbnormalReason != "" {
			return nodeOutcome{Status: NodePaused, Error: reasonProcessExit, MsgID: res.MsgID}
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
// 交接内容与 routes；没有就留「已暂停」并写原因（没人写卡 / 卡写坏）。无人值守下
// 没交接卡照样要催（与正常路径同一口径：催到上限留已暂停），不能因为「先被敦促
// 过别提问」就绕过去。
func (e *engine) outcomeFromMessage(ctx context.Context, st nodeStart, nodeSess string, msgID int64) nodeOutcome {
	h, pf := handoffFromMessageDetailed(nodeSess, msgID)
	if h != nil {
		// 无人值守下走向一条都没命中（又没有无条件边）：催它重选，不直接暂停。
		if st.Unattended && e.routeMissed(st.Node.ID, h.Routes) {
			return e.nudgeHandoff(ctx, st, nodeSess, msgID, nil, true)
		}
		return nodeOutcome{Status: NodeSucceeded, Output: h.Content, MsgID: msgID, Handoff: h}
	}
	if st.Unattended {
		return e.nudgeHandoff(ctx, st, nodeSess, msgID, pf, false)
	}
	if pf != nil {
		return handoffParseFailedOutcome(nodeSess, msgID, pf)
	}
	out := clipText(assistantOutput(nodeSess, msgID), maxStepChars*2)
	return nodeOutcome{Status: NodePaused, Output: out, Error: reasonNoHandoff, MsgID: msgID}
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
