// Package sessionexport 把一个会话的正文与工具调用明细渲染成一段纯文本。
//
// 它给 export_session 工具用：会话整段写成一个普通文本文件，AI 之后用现成的
// read / grep / glob 自己在里面翻，而不是让平台替它决定「应该看哪几段」。
// 因此这里只做「拼文本」——不碰数据库、不碰 HTTP、不写文件，调用方把消息和
// 工具调用记录喂进来，单测也能这么喂。
//
// 两个必须知道的存取事实（改这个包之前先看）：
//
//  1. chat_history.content 里存的是**精简版**内容块：model.ContentBlock.MarshalJSON
//     故意剥掉了 tool_use 的 input/output，只留名字、状态与摘要；真正的工具明细
//     在 chat_tool_calls 表里。所以渲染时必须按 message_id + tool id 从调用方
//     传入的 ToolCalls 补回来，否则导出的工具块是空壳。
//  2. 内容块不能被反序列化成 model.ContentBlock 再序列化回去——那一步会把
//     input/output 再剥一次（同一个坑 internal/service/session_share_payload.go
//     顶部写过）。这里把块当 json.RawMessage 处理：认识的类型按字段渲染，
//     不认识的类型原样抄进去，绝不静默丢块。
package sessionexport

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/chatcontent"
	"clawbench/internal/model"
)

// wideRule 是分隔线。固定宽度，方便 grep 定位消息边界。
const wideRule = "================================================================================"

// formatLegend 是写在文件头里的格式图例。
//
// 给模型的工具描述只讲了大意（「每条消息的头带 message_id」），没讲这些字面
// 记号长什么样。没有图例，模型想 grep 只能先 read 一段样板再猜，猜错就白跑
// 一次往返。图例让文件自己解释自己：格式以后改了，这里跟着改，不会和任何
// 外部说明对不上。改动这里必须同步 TestRenderIncludesMessageIDAndToolDetail
// 里钉住的那几个记号。
const formatLegend = `# FORMAT:
#   ====...====                      message separator (80 '=' characters)
#   [message_id=<id>] <n>/<total>  <speaker>  <RFC3339 time>    message header
#   ---- tool: <name>  (<done|unfinished> <status> · <ms> · id=<tool id>) ----
#   INPUT:                            label line; the next line is the tool's
#                                     arguments as JSON
#   OUTPUT:                           label line; the following lines are the
#                                     tool's result, verbatim
#   FILES: <path>, <path>            attachments listed on the line under the header
#   <speaker> is the role (user | assistant | system); group chats add the member
#   name as assistant(<name>). Thinking blocks are not exported.`

// ToolCall 是一条工具调用的明细，字段与 chat_tool_calls 表对齐。
//
// 用本地类型而不是 service.ToolCallRecord：这个包只负责渲染，不依赖
// internal/service，handler 负责把两边接上。
type ToolCall struct {
	MessageID  int64
	ToolID     string
	Name       string
	Input      string // 原始 JSON 文本（chat_tool_calls.input）
	Output     string
	Status     string
	Done       bool
	DurationMs int
}

// Options 是会话级信息与会话外的补充数据。
type Options struct {
	SessionID  string
	Title      string
	Backend    string
	ExportedAt time.Time
	// Speakers 是群聊会话里「成员行 id → 显示名」。群消息的 role 全是
	// assistant，说话人记在 chat_history.agent_id 上；不解析这张表，导出的
	// 文件里就分不清是谁在说话。普通单智能体会话的 agent_id 为空，用不上。
	Speakers map[string]string
	// ToolCalls 是全部消息的工具调用明细（chat_tool_calls 的行）。
	ToolCalls []ToolCall
}

// Render 按时间正序把会话拼成纯文本。
//
// 格式约定（改动会影响 AI 的用法，改前先想清楚）：
//
//   - 头部列出会话 id / 标题 / 后端 / 导出时间 / 消息条数；
//   - 每条消息一个头，头里一定带 message_id——它和搜索返回的 message_id 是
//     同一个号，AI 用 grep 就能直接跳到那条消息；
//   - 工具调用单独成块，输入输出原样写全（不截断：截了没有别处可补）；
//   - 思考过程不导出（量大，且对「当时发生了什么」没有增量信息）。
func Render(msgs []model.ChatMessage, opt Options) string {
	var b strings.Builder

	title := opt.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(&b, "%s\n", wideRule)
	fmt.Fprintf(&b, "# SESSION %s\n", opt.SessionID)
	fmt.Fprintf(&b, "# TITLE: %s\n", title)
	if opt.Backend != "" {
		fmt.Fprintf(&b, "# BACKEND: %s\n", opt.Backend)
	}
	if !opt.ExportedAt.IsZero() {
		fmt.Fprintf(&b, "# EXPORTED: %s\n", opt.ExportedAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "# MESSAGES: %d\n", len(msgs))
	fmt.Fprintf(&b, "%s\n", formatLegend)
	fmt.Fprintf(&b, "%s\n", wideRule)

	callsByMsg := groupToolCalls(opt.ToolCalls)

	for i, m := range msgs {
		b.WriteString("\n")
		fmt.Fprintf(&b, "%s\n", wideRule)
		fmt.Fprintf(&b, "[message_id=%d] %d/%d  %s  %s\n",
			m.ID, i+1, len(msgs), speakerLabel(m, opt.Speakers), m.CreatedAt.UTC().Format(time.RFC3339))
		fmt.Fprintf(&b, "%s\n\n", wideRule)
		renderMessageBody(&b, m, callsByMsg[m.ID])
	}
	return b.String()
}

// speakerLabel 是消息头里的说话人一栏。
func speakerLabel(m model.ChatMessage, speakers map[string]string) string {
	label := m.Role
	if m.AgentID != "" {
		name := speakers[m.AgentID]
		if name == "" {
			// 解析不到名字（成员被删、旧数据）就把 id 抄上，别写成无名氏。
			name = m.AgentID
		}
		label += "(" + name + ")"
	}
	if m.Source == "scheduled" {
		label += " [scheduled task]"
	}
	if m.Injected {
		label += " [injected mid-turn]"
	}
	return label
}

// groupToolCalls 把工具调用记录按消息分好，便于逐条消息渲染。
func groupToolCalls(calls []ToolCall) map[int64]map[string]ToolCall {
	out := map[int64]map[string]ToolCall{}
	for _, c := range calls {
		if c.ToolID == "" {
			continue
		}
		byTool := out[c.MessageID]
		if byTool == nil {
			byTool = map[string]ToolCall{}
			out[c.MessageID] = byTool
		}
		byTool[c.ToolID] = c
	}
	return out
}

// renderMessageBody 写一条消息的正文：附件行 + 正文块。
func renderMessageBody(b *strings.Builder, m model.ChatMessage, calls map[string]ToolCall) {
	if line := filesLine(m.Files); line != "" {
		fmt.Fprintf(b, "FILES: %s\n\n", line)
	}
	blocks := parseBlocks(m.Content)
	if len(blocks) == 0 {
		writePlain(b, m.Content)
		return
	}
	for _, raw := range blocks {
		renderBlock(b, raw, calls)
	}
}

// filesLine 列出一条消息带的附件（只有路径，不带内容）。
func filesLine(files []model.FileEntry) string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		p := f.Path
		if p == "" {
			p = f.URL
		}
		if p != "" {
			paths = append(paths, p)
		}
	}
	return strings.Join(paths, ", ")
}

// parseBlocks 取内容里的块数组（原样字节，不做结构体转换）。
//
// 解析不出来或没有 blocks 键时返回 nil：调用方按纯文本处理。这样普通的
// 用户消息（就是一段文本）与历史那种 ACP 包裹都能落到同一条降级路径上。
func parseBlocks(content string) []json.RawMessage {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	var wrapper struct {
		Blocks []json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
		return nil
	}
	return wrapper.Blocks
}

// writePlain 写一条没有块结构的消息：优先取纯文本，认不出的形状原样保留。
func writePlain(b *strings.Builder, content string) {
	text := chatcontent.ExtractPlainText(content)
	if strings.TrimSpace(text) == "" {
		// 认不出的包裹形状（ExtractPlainText 对「认得出的空包裹」返回空串）：
		// 只要原文不是空的就照抄，别把内容静默丢掉。
		text = content
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	b.WriteString(trimmed)
	b.WriteString("\n\n")
}

// renderBlock 写一个内容块。
func renderBlock(b *strings.Builder, raw json.RawMessage, calls map[string]ToolCall) {
	var blk model.ContentBlock
	if err := json.Unmarshal(raw, &blk); err != nil {
		// 连 type 都读不出来的块：原样抄进去。
		b.WriteString(strings.TrimSpace(string(raw)))
		b.WriteString("\n\n")
		return
	}
	switch blk.Type {
	case "thinking":
		// 思考过程刻意不导出。
		return
	case "tool_use":
		renderToolUse(b, blk, calls)
	case "text":
		writeText(b, blk.Text)
	default:
		if blk.Text != "" {
			fmt.Fprintf(b, "---- %s ----\n", blk.Type)
			writeText(b, blk.Text)
			return
		}
		b.WriteString(strings.TrimSpace(string(raw)))
		b.WriteString("\n\n")
	}
}

// writeText 写一段文本正文。
func writeText(b *strings.Builder, text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	b.WriteString(trimmed)
	b.WriteString("\n\n")
}

// renderToolUse 写一个工具调用块：名称、状态、耗时，以及完整输入输出。
//
// 明细优先取 chat_tool_calls（权威），取不到再退回内容块里带的（交互类工具
// AskUserQuestion / PermissionApproval 的 input 是内联存着的，没有侧表行）。
func renderToolUse(b *strings.Builder, blk model.ContentBlock, calls map[string]ToolCall) {
	name := blk.Name
	status := blk.Status
	done := blk.Done
	duration := blk.DurationMs
	input := ""
	output := blk.Output

	if call, ok := calls[blk.ID]; ok {
		if call.Name != "" {
			name = call.Name
		}
		status = call.Status
		done = call.Done
		if call.DurationMs > 0 {
			duration = call.DurationMs
		}
		input = strings.TrimSpace(call.Input)
		if call.Output != "" {
			output = call.Output
		}
	}
	if name == "" {
		name = "(unknown tool)"
	}
	if input == "" || input == "null" {
		if len(blk.Input) > 0 {
			if data, err := json.Marshal(blk.Input); err == nil {
				input = string(data)
			}
		}
	}
	if input == "" {
		input = "{}"
	}

	state := "unfinished"
	if done {
		state = "done"
	}
	if status != "" {
		state += " " + status
	}
	if duration > 0 {
		state += fmt.Sprintf(" · %dms", duration)
	}
	if blk.ID != "" {
		state += " · id=" + blk.ID
	}

	fmt.Fprintf(b, "---- tool: %s  (%s) ----\n", name, state)
	fmt.Fprintf(b, "INPUT:\n%s\n", input)
	if strings.TrimSpace(output) == "" {
		b.WriteString("OUTPUT: (empty)\n\n")
		return
	}
	fmt.Fprintf(b, "OUTPUT:\n%s\n\n", strings.TrimRight(output, "\n"))
}
