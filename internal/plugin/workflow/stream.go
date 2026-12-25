package workflow

import (
	"fmt"
	"log/slog"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

// stream.go 往运行会话写消息（规格 11.2）。
//
// AddSystemMessage 只落库、不广播；每条系统消息都要配一次 ws.EmitToSession，
// 否则用户要刷新才看得到（执行器里也是两步）。

// streamHooks 是本包写运行会话的接缝。生产直接调 service；测试换成假实现，
// 免得引擎用例依赖 chat_history / 会话表 / WS。每次都读，不缓存旧值。
var streamHooks = struct {
	system        func(projectPath, sessionID, text string)
	user          func(projectPath, sessionID, text string)
	nodeUser      func(projectPath, sessionID, speakerID, text string) int64
	nodeUserFiles func(projectPath, sessionID, speakerID, text string, files []model.FileEntry) int64
	nodePrompt    func(projectPath, sessionID, speakerID, text string) int64
	done          func(sessionID string)
	finup         func(sessionID string, msgID int64)
	card          func(projectPath, sessionID string, block model.ContentBlock) (int64, error)
}{
	system:        defaultSystemMessage,
	user:          defaultUserMessage,
	nodeUser:      defaultNodeUserMessage,
	nodeUserFiles: defaultNodeUserMessageWithFiles,
	nodePrompt:    defaultNodePromptMessage,
	done: func(sessionID string) {
		if sessionID != "" {
			ws.EmitToSession(sessionID, ai.StreamEvent{Type: "done"})
		}
	},
	finup: defaultNodeFinalize,
	card:  defaultCardMessage,
}

// emitSystem 写一条 system 消息并实时广播到运行会话。
func emitSystem(projectPath, runSessionID, text string) {
	streamHooks.system(projectPath, runSessionID, text)
}

// emitUser 写一条用户消息（运行输入 / 回答 / 打回意见）并广播。
func emitUser(projectPath, runSessionID, text string) {
	if text == "" {
		return
	}
	streamHooks.user(projectPath, runSessionID, text)
}

// emitNodeUser 写一条节点会话里的用户消息（追问 / 回答 / 节点这一轮的提示词）。
//
// **落库在节点会话自己身上**（第三个参数就是那条节点会话），事件仍广播在运行
// 会话上：运行总览屏订阅的是运行会话，用户发出去的那句话要立刻出现在他眼前。
// 一次执行一条会话之后，节点会话才是这条对话的主人。
//
// 返回落库的消息 id（写失败返回 0）：节点轮的提示词要靠它告诉 BuildChatRequest
// 「本轮的用户消息已经落库了」，否则内置专家会把同一段话从历史里再放送一遍。
func emitNodeUser(projectPath, runSessionID, nodeSessionID, text string) int64 {
	if text == "" {
		return 0
	}
	return streamHooks.nodeUser(projectPath, runSessionID, nodeSessionID, text)
}

// emitNodeUserFiles 与 emitNodeUser 相同，但把附件也一起落库（追问带附件时用）。
// 返回落库的消息 id（失败 0）。
func emitNodeUserFiles(projectPath, runSessionID, nodeSessionID, text string, files []model.FileEntry) int64 {
	if len(files) == 0 {
		return emitNodeUser(projectPath, runSessionID, nodeSessionID, text)
	}
	return streamHooks.nodeUserFiles(projectPath, runSessionID, nodeSessionID, text, files)
}

// nodeUserPrompt 把「用户自己说的话」组装成模型看到的提示词：附件前缀 +
// 显式 #skill 引用。与单聊（handler 的 AIChat）同一套，别在这里另写一份。
//
// slash 命令（/compact 等）不拼附件前缀：ACP 智能体靠开头的 "/" 识别命令，
// 前缀会把 "/" 顶掉、命令失效（与单聊 isSlashCmd 分支同一口径）。
func nodeUserPrompt(text string, files []model.FileEntry, projectPath, sessionID string) string {
	prompt := text
	if !ai.IsACPSlashCommand(text) {
		prompt = service.UserTextWithAttachments(text, files)
	}
	if injected := service.RenderUserCommandInjection(text, projectPath, sessionID); injected != "" {
		prompt = injected + "\n\n" + prompt
	}
	return prompt
}

func defaultSystemMessage(projectPath, runSessionID, text string) {
	id, err := service.AddSystemMessage(projectPath, runSessionID, text)
	if err != nil {
		slog.Warn("workflow: write system message failed", "session", runSessionID, "err", err)
		return
	}
	ws.EmitToSession(runSessionID, ai.StreamEvent{
		Type:          "system_message",
		SystemMessage: &ai.SystemMessageData{MessageID: id, Content: text},
	})
}

func defaultUserMessage(projectPath, runSessionID, text string) {
	id, err := service.AddChatMessage(projectPath, "workflow", runSessionID, "user", text, nil, false, "")
	if err != nil {
		slog.Warn("workflow: write user message failed", "session", runSessionID, "err", err)
		return
	}
	ws.EmitToSession(runSessionID, ai.StreamEvent{
		Type:        "user_message",
		UserMessage: &ai.UserMessageData{MessageID: id, Content: text},
	})
}

func defaultNodeUserMessage(projectPath, runSessionID, nodeSessionID, text string) int64 {
	return defaultNodeUserMessageWithFiles(projectPath, runSessionID, nodeSessionID, text, nil)
}

func defaultNodeUserMessageWithFiles(projectPath, runSessionID, nodeSessionID, text string, files []model.FileEntry) int64 {
	id, err := service.AddChatMessageWithAgent(projectPath, "workflow", nodeSessionID, "user", text, files, false, "", nodeSessionID)
	if err != nil {
		slog.Warn("workflow: write node user message failed", "session", nodeSessionID, "err", err)
		return 0
	}
	ws.EmitToSession(runSessionID, ai.StreamEvent{
		Type:        "user_message",
		UserMessage: &ai.UserMessageData{MessageID: id, Content: text, Files: files, SpeakerID: nodeSessionID, SessionID: nodeSessionID},
	})
	return id
}

// emitNodePrompt 写节点这一轮自己的提示词（不是用户打的字，是引擎拼的任务书）。
//
// 它仍是一条 role='user' 的普通消息——模型要当用户输入读它，内置专家也靠它
// 重放历史；只是带上 source=workflow_prompt 标签，让界面把它折成一行系统样式
// 的「这一步的提示词 · N 字」，点开看全文。追问、回答提问走的是 emitNodeUser，
// 不带这个标签，照常是用户气泡。
func emitNodePrompt(projectPath, runSessionID, nodeSessionID, text string) int64 {
	if text == "" {
		return 0
	}
	return streamHooks.nodePrompt(projectPath, runSessionID, nodeSessionID, text)
}

func defaultNodePromptMessage(projectPath, runSessionID, nodeSessionID, text string) int64 {
	id, err := service.AddChatMessageWithAgent(projectPath, "workflow", nodeSessionID, "user", text, nil, false, "", nodeSessionID, service.MessageSourceWorkflowPrompt)
	if err != nil {
		slog.Warn("workflow: write node prompt message failed", "session", nodeSessionID, "err", err)
		return 0
	}
	ws.EmitToSession(runSessionID, ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID: id, Content: text, SpeakerID: nodeSessionID, SessionID: nodeSessionID,
			Source: service.MessageSourceWorkflowPrompt,
		},
	})
	return id
}

// streamStepStart 写「第 N 步 · 节点名 · 智能体」分隔行。
func (e *engine) streamStepStart(run *Run, n Node) {
	agent := agentDisplay(n.AgentID)
	e.sys(run, fmt.Sprintf("第 %d 步 · %s · %s", e.stepIndex(n.ID), n.Name, agent))
}

// streamSkipped 写「已跳过」。
func (e *engine) streamSkipped(run *Run, n Node) {
	e.sys(run, fmt.Sprintf("第 %d 步 · %s 已跳过（分支未选中）", e.stepIndex(n.ID), n.Name))
}

// streamReentered 写「重新进入」：之前被跳过的节点又被走通的入边激活了（规格 8.3 末段）。
func (e *engine) streamReentered(run *Run, n Node) {
	e.sys(run, fmt.Sprintf("第 %d 步 · %s 重新进入", e.stepIndex(n.ID), n.Name))
}

// streamEdgeTaken 写边判定留痕：只写走了的那条（规格 11.2 / 吸收第 3 条）。
func (e *engine) streamEdgeTaken(run *Run, from Node, e2 *Edge, to Node) {
	label := e2.Label
	if label == "" {
		label = e2.ID
	}
	e.sys(run, fmt.Sprintf("「%s」走「%s」→「%s」", from.Name, label, to.Name))
}

// streamRunEnd 写运行结束的说明。
func (e *engine) streamRunEnd(run *Run, summary string) {
	e.sys(run, summary)
}

// sys 是 streamStepStart 等的底层：写一条系统消息。
func (e *engine) sys(run *Run, text string) {
	emitSystem(e.projectPath, run.SessionID, text)
}

// stepIndex 返回节点在快照里的 1-based 序号（展示用）。
func (e *engine) stepIndex(nodeID string) int {
	if e.idx == nil {
		return 0
	}
	for i, id := range e.idx.nodeID {
		if id == nodeID {
			return i + 1
		}
	}
	return 0
}

// agentDisplay 返回智能体的展示名。
func agentDisplay(agentID string) string {
	if agentID == "" {
		return "未选专家"
	}
	if a := model.GetAgent(agentID); a != nil && a.Name != "" {
		return a.Name
	}
	return agentID
}

// ---- 确认卡片 / 提问卡片 ----

// CardKind 是卡片工具的块名。前端按这个 name 渲染确认卡。
const (
	confirmToolName = "WorkflowConfirm"
	askToolName     = "AskUserQuestion"
)

// confirmCardInput 是 WorkflowConfirm 块的 input（前端契约）。
type confirmCardInput struct {
	RunID  string `json:"runId"`
	NodeID string `json:"nodeId"`
	// ExecID 是这次执行那行 workflow_run_nodes 的 id。一次执行一条会话之后，
	// 同一节点可能有多张确认卡；节点视图靠它认出「这张卡属于我正在看的那次
	// 执行」，不会把别的轮次的卡一起摆出来。
	ExecID  string `json:"execId,omitempty"`
	Title   string `json:"title"`
	Preview string `json:"preview"`
	// RejectTargets 是打回可选的步骤（这个节点的上游专家节点）。打回目标不再
	// 在流程配置里定死，而是用户在卡片上当场选。
	RejectTargets []confirmTarget `json:"rejectTargets,omitempty"`
}

// confirmTarget 是一个打回候选：节点 id + 显示名。
type confirmTarget struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// writeCardMessage 往运行会话写一条只含一张卡片的 assistant 消息，并实时广播
// 成一个新气泡（stream_start → final_blocks → stream_finalize），与群聊成员
// 开新气泡的链路一致。
func writeCardMessage(projectPath, runSessionID string, block model.ContentBlock) (int64, error) {
	return streamHooks.card(projectPath, runSessionID, block)
}

func defaultCardMessage(projectPath, sessionID string, block model.ContentBlock) (int64, error) {
	// 落库用对象信封（{"blocks":[…]}）。信封里没有 metadata——卡片消息不是
	// 模型回复，没有生成信息可带。
	content, err := marshalBlocks([]model.ContentBlock{block}, `{"blocks":[]}`)
	if err != nil {
		return 0, err
	}
	id, err := service.AddChatMessage(projectPath, "workflow", sessionID, "assistant", content, nil, false, "")
	if err != nil {
		return 0, err
	}
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type:        "stream_start",
		StreamStart: &ai.StreamStartData{MessageID: id},
	})
	ws.EmitToSession(sessionID, ai.StreamEvent{Type: "final_blocks", Blocks: []model.ContentBlock{block}})
	ws.EmitToSession(sessionID, ai.StreamEvent{
		Type:         "stream_finalize",
		StreamFinish: &ai.StreamFinishData{MessageID: id},
	})
	return id, nil
}
