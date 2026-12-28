package workflow

import (
	"log/slog"
	"strings"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// handoff.go 是「交接卡」（handoff card）的落点：AI 在回复末尾写一张 cb-card
// 的 handoff 卡片块，引擎读它就算这一步做完了。
//
//   - 卡里的 handoff 是交给下一步的内容（下游 {{prev}} / {{step:id}} 取的就是它）；
//   - 卡里的 routes 是这个节点命中的条件边 id（数组，可以一次命中多条线）；
//   - 节点开着「交接前问我」且这次运行是交互式时，节点停在「等你回答」，等用户
//     点「提交到下一步」；关着（或无人值守）时自动提交、直接往下走。
//
// 旧的 cb-schedule 调度块（workflow-route / clarify-done）已整体删除。

// handoffInfo 是一次节点执行交出的交接卡信息。
type handoffInfo struct {
	// SessionID 是写这张卡的节点会话（卡片结算用它）。
	SessionID string
	// CardID 是那张 card 块的 id。
	CardID string
	// Content 是交给下一步的内容（卡里的 handoff）。
	Content string
	// Routes 是卡里写的条件边 id（已按本节点的条件边过滤）。
	Routes []string
}

// routePrompt 是一条「条件提示词」出边的注入信息：用户写的条件 + 隐藏标签值
// （用边 id，用户看不到）。
type routePrompt struct {
	edgeID    string
	condition string
}

// routeSpec 是注入给模型的条件边素材：条件提示词（每条出边一条）。
type routeSpec struct {
	prompts []routePrompt
}

// routeLabels 收集节点出边上的全部条件边（按出边顺序）。
func (e *engine) routeLabels(nodeID string) routeSpec {
	return routeLabelsFor(e.idx, nodeID)
}

// routeLabelsFor 与 routeLabels 同义，给只有图索引、没有引擎的调用方用
// （SubmitHandoff 判走向时不值得为它建一个引擎）。
func routeLabelsFor(idx *graphIndex, nodeID string) routeSpec {
	var spec routeSpec
	for _, edge := range idx.out[nodeID] {
		if edge.Condition.Type != ConditionPrompt {
			continue
		}
		cond := strings.TrimSpace(edge.Condition.Prompt)
		if cond == "" {
			continue
		}
		spec.prompts = append(spec.prompts, routePrompt{edgeID: edge.ID, condition: cond})
	}
	return spec
}

// handoffNoteSentinel 是引擎追加的交接卡说明的标记：判重只认它，不认用户
// 自己提示词里提到的 "card":"handoff"（那只是举例，不该让引擎停止追加说明）。
const handoffNoteSentinel = "完成这一步后，在回复末尾写一张 handoff 交接卡"

// handoffSubmitAnswer 是交接卡唯一认可的答案 id 与选项值（「提交到下一步」）。
const handoffSubmitAnswer = "submit"

// injectHandoffNote 在提示词末尾追加交接卡说明（每一步都要交出一张交接卡）。
//
// 说明只追加一次；但**条件边的对照表每次都要在**：用户自己教过模型写交接卡时
// 说明可以不追加，边 id 与条件的对应关系不能缺，否则条件边永远命中不了。
func injectHandoffNote(prompt string, spec routeSpec) string {
	if hasHandoffNote(prompt) {
		if len(spec.prompts) == 0 || hasRouteTable(prompt) {
			return prompt
		}
		return prompt + "\n\n" + routeTable(spec)
	}
	return prompt + "\n\n" + handoffInstruction(spec)
}

// hasHandoffNote 报告提示词里是否已经写了交接卡说明（用户自己教过模型时）。
func hasHandoffNote(text string) bool {
	return strings.Contains(text, handoffNoteSentinel)
}

// hasRouteTable 报告提示词里是否已经列了条件边的对照表。
func hasRouteTable(text string) bool {
	return strings.Contains(text, "出边的条件（命中哪条就把它的边 id 写进 routes")
}

// routeTable 是条件边 id → 白话条件的对照表（教模型把命中的边 id 写进 routes）。
func routeTable(spec routeSpec) string {
	var b strings.Builder
	b.WriteString("出边的条件（命中哪条就把它的边 id 写进 routes；可以同时命中多条；都不满足就不写）：")
	for _, p := range spec.prompts {
		b.WriteString("\n- " + p.edgeID + "：" + p.condition)
	}
	return b.String()
}

// handoffInstruction 是追加给模型的说明。
//
// 最要紧的一句是「下一步唯一能看到的就是这张卡里的 handoff」：模型很容易以为
// 自己回复的正文下一步也读得到，于是把成品写在正文、卡里只放个梗概，下一步拿
// 到的就只有梗概。要交接时正文尽量简短（只是给人看的旁白）；想跟用户聊天、
// 澄清时不用写卡，把话写在正文里让用户看懂就行。
func handoffInstruction(spec routeSpec) string {
	var b strings.Builder
	b.WriteString("完成这一步后，在回复末尾写一张 handoff 交接卡（cb-card 块）：handoff 是交给下一步的内容（Markdown），routes 是命中的出边 id（可多个；没有就省略）。")
	b.WriteString("\n- 下一步唯一能看到的，就是这张卡里 handoff 写的内容（以及写进 routes 的走向）——它看不到你的回复正文。凡是要交给下一步的东西（成品、原文、数据、清单），必须**完整**写进 handoff，不要只写摘要、大纲或「详见上文」。")
	b.WriteString("\n- 要交接时，正文尽量简短（正文只是给人看的旁白）；想跟用户聊天、提问或澄清时不用写交接卡，把话写在正文里让用户看懂就行，用户会直接回复你。")
	if ex := handoffExample(); ex != "" {
		b.WriteString("\n" + ex)
	}
	if len(spec.prompts) > 0 {
		b.WriteString("\n\n" + routeTable(spec))
	}
	return strings.TrimRight(b.String(), "\n")
}

// handoffExample 是教给模型的示例块（来自 cardkit 的内置声明，形状不会漂）。
func handoffExample() string {
	spec, ok := cardkit.Get(cardkit.TagHandoff)
	if !ok {
		return ""
	}
	return cardkit.FormatExample(spec)
}

// handoffNudgeText 是无人值守下模型没写交接卡时催它写的那句（带上形状）。
func handoffNudgeText() string {
	text := "你还没有交出交接卡：请在回复末尾写一张 handoff 交接卡（handoff 是交给下一步的内容，routes 是命中的出边 id，可多个）。" +
		"注意下一步只能看到 handoff 里的内容、看不到你的回复正文，要交给它的东西必须完整写进 handoff。"
	if ex := handoffExample(); ex != "" {
		text += "\n" + ex
	}
	return text
}

// handoffFromMessage 从一条节点会话消息里找交接卡（从后往前，取最新一张）。
func handoffFromMessage(sessionID string, msgID int64) *handoffInfo {
	if msgID <= 0 || sessionID == "" {
		return nil
	}
	var content string
	if err := readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ? AND session_id = ?`, msgID, sessionID).Scan(&content); err != nil {
		return nil
	}
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return nil
	}
	return handoffFromBlocks(sessionID, blocks)
}

// handoffFromBlocks 在块列表里找最后一张交接卡。
func handoffFromBlocks(sessionID string, blocks []model.ContentBlock) *handoffInfo {
	for i := len(blocks) - 1; i >= 0; i-- {
		b := blocks[i]
		if b.Type != "card" || b.Name != cardkit.TagHandoff {
			continue
		}
		content := strings.TrimSpace(strInput(b.Input, "handoff"))
		if content == "" {
			continue
		}
		return &handoffInfo{SessionID: sessionID, CardID: b.ID, Content: content, Routes: stringList(b.Input["routes"])}
	}
	return nil
}

// filterHandoffRoutes 只留本节点带条件提示词的出边 id（写错 / 别的边的 id 丢掉）。
func filterHandoffRoutes(spec routeSpec, routes []string) []string {
	if len(routes) == 0 {
		return nil
	}
	var out []string
	for _, r := range routes {
		matched := false
		for _, p := range spec.prompts {
			if p.edgeID == r {
				matched = true
				break
			}
		}
		if !matched {
			slog.Warn("workflow: handoff routes names an edge that is not a conditional outbound edge", "edge", r)
			continue
		}
		out = append(out, r)
	}
	return out
}

func strInput(in map[string]any, key string) string {
	v, _ := in[key].(string)
	return v
}

// stringList 把 JSON 数组（[]any）或 []string 收成去重字符串切片。
func stringList(v any) []string {
	var raw []string
	switch t := v.(type) {
	case []string:
		raw = t
	case []any:
		for _, x := range t {
			s, _ := x.(string)
			raw = append(raw, s)
		}
	default:
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// settleHandoffCard 把一张交接卡标成已提交（自动提交时用：卡片显示「已提交」）。
func settleHandoffCard(h *handoffInfo) {
	if h == nil || h.SessionID == "" || h.CardID == "" || !store.ReadDBReady() {
		return
	}
	answers := []model.CardAnswer{{ID: handoffSubmitAnswer, Selected: []string{handoffSubmitAnswer}}}
	ok, err := cardsettle.SettleCardAnswer(h.SessionID, h.CardID, cardkit.TagHandoff, "交接", answers, "settled")
	if err != nil {
		slog.Warn("workflow: settle handoff card failed", "session", h.SessionID, "card", h.CardID, "err", err)
		return
	}
	if ok {
		cardsettle.BroadcastCardUpdate(h.SessionID, h.CardID, cardkit.TagHandoff, "交接", "settled", answers)
	}
}
