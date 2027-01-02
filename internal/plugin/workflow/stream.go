package workflow

import (
	"log/slog"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

// stream.go 写节点会话的消息（规格 11.2）。
//
// **运行会话（主会话）只是壳：一条聊天记录都不写。** 节点的提示词、用户追问、
// 回答、产出都在各自的节点会话里；运行进度、暂停原因、哪一步在跑全在
// workflow_runs / workflow_run_nodes 里，界面从运行详情算，不靠系统行。
//
// streamHooks 是本包写消息的接缝。生产直接调 service；测试换成假实现，
// 免得引擎用例依赖 chat_history / 会话表 / WS。每次都读，不缓存旧值。
var streamHooks = struct {
	nodeUser      func(projectPath, sessionID, speakerID, text string) int64
	nodeUserFiles func(projectPath, sessionID, speakerID, text string, files []model.FileEntry) int64
	nodePrompt    func(projectPath, sessionID, speakerID, text string) int64
	done          func(sessionID string)
	finup         func(sessionID string, msgID int64)
}{
	nodeUser:      defaultNodeUserMessage,
	nodeUserFiles: defaultNodeUserMessageWithFiles,
	nodePrompt:    defaultNodePromptMessage,
	done: func(sessionID string) {
		if sessionID != "" {
			ws.EmitToSession(sessionID, ai.StreamEvent{Type: "done"})
		}
	},
	finup: defaultNodeFinalize,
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
