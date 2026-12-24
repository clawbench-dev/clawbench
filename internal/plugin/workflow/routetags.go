package workflow

import (
	"encoding/json"
	"log/slog"
	"strings"

	"clawbench/internal/blockfence"
	"clawbench/internal/model"
)

// routetags.go 把「路由信号」接到边判定上（规格 8.2）：
//
//   - 出边里有路由条件的节点，提示词末尾追加一段「可选路由」说明；
//   - 回合结束后从最终正文里解析 workflow-route 块（cb-schedule 围栏 + 一个 JSON
//     对象：{"schedule":"workflow-route","data":{"route":"<值>"}}），填进
//     nodeOutcome.Routes；
//   - 块是给引擎读的，气泡正文里不能留：落库后把块从正文块里删掉。
//
// 块是引擎私有调度块（见 internal/blockfence）：不进卡片注册表、不画成卡片。旧 XML 标签不再识别。

// routePrompt 是一条「条件提示词」出边的注入信息：用户写的条件 + 隐藏标签值
// （用边 id，用户看不到）。
type routePrompt struct {
	edgeID    string
	condition string
}

// routeSpec 是注入给模型的路由说明素材：条件提示词（每条出边一条）。
type routeSpec struct {
	prompts []routePrompt
}

func (s routeSpec) empty() bool { return len(s.prompts) == 0 }

// routeLabels 收集节点出边上的全部路由条件（按出边顺序）。
func (e *engine) routeLabels(nodeID string) routeSpec {
	var spec routeSpec
	for _, edge := range e.idx.out[nodeID] {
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

// injectRouteLabels 在有路由条件时给提示词追加一段说明；已经写过的不重复追加。
func injectRouteLabels(prompt string, spec routeSpec) string {
	if spec.empty() || hasRouteBlock(prompt) {
		return prompt
	}
	return prompt + "\n\n" + routeInstruction(spec)
}

// hasRouteBlock 报告提示词里是否已经写了路由块说明（用户自己教过模型时）。
func hasRouteBlock(text string) bool {
	if !strings.Contains(strings.ToLower(text), blockfence.ScheduleLanguage) {
		return false
	}
	for _, b := range blockfence.Scan(text, blockfence.ScheduleLanguage) {
		if b.Name == blockfence.SchedWorkflowRoute {
			return true
		}
	}
	return false
}

// routeExample 是教给模型的示例块（把占位符换成真实值）。
func routeExample(value string) string {
	return "```" + blockfence.ScheduleLanguage + "\n" +
		`{"schedule":"` + blockfence.SchedWorkflowRoute + `","data":{"route":` + jsonString(value) + `}}` + "\n```"
}

// jsonString quotes s as a JSON string. Marshaling a string cannot fail.
func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// routeInstruction 是追加给模型的说明。
func routeInstruction(spec routeSpec) string {
	var b strings.Builder
	if len(spec.prompts) > 0 {
		b.WriteString("完成这一步后，根据结果在回复末尾输出对应的块（只输出命中的那个；都不满足就不输出）：\n")
		for _, p := range spec.prompts {
			b.WriteString("- 如果：")
			b.WriteString(p.condition)
			b.WriteString(" →\n")
			b.WriteString(routeExample(p.edgeID))
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// parseRoutes 从正文里解析全部 workflow-route 块，去重（保持首次出现顺序）。
// 只认 JSON 合格且 data.route 为非空字符串的块。
func parseRoutes(text string) []string {
	if !strings.Contains(strings.ToLower(text), blockfence.ScheduleLanguage) {
		return nil
	}
	var routes []string
	seen := map[string]bool{}
	for _, b := range blockfence.Scan(text, blockfence.ScheduleLanguage) {
		if b.Name != blockfence.SchedWorkflowRoute {
			continue
		}
		v := routeValue(b)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		routes = append(routes, v)
	}
	return routes
}

// routeValue reads data.route out of a workflow-route block ("" when absent or
// not a valid object with a string field).
func routeValue(b blockfence.Block) string {
	if !b.Valid || len(b.Data) == 0 {
		return ""
	}
	var data struct {
		Route string `json:"route"`
	}
	if err := json.Unmarshal(b.Data, &data); err != nil {
		return ""
	}
	return strings.TrimSpace(data.Route)
}

// stripRouteTags 删除正文里的全部 workflow-route 块（不论 data 是否有效：
// 引擎标记不能漏给用户），并收掉因此留下的空白。
func stripRouteTags(text string) string {
	if !strings.Contains(strings.ToLower(text), blockfence.ScheduleLanguage) {
		return text
	}
	out := blockfence.Replace(text, blockfence.ScheduleLanguage, func(b blockfence.Block) bool {
		return b.Name == blockfence.SchedWorkflowRoute
	}, func(blockfence.Block) string { return "" })
	return strings.TrimSpace(out)
}

// cleanNodeOutput 是 agent 节点写回前的统一收尾：解析块填进 Routes、从产出
// 里删掉块、再把落库消息里的块抹掉（气泡正文不该出现引擎标记）。
func (e *engine) cleanNodeOutput(out nodeOutcome) nodeOutcome {
	// 入口澄清的结束块和路由块一样是引擎标记：先读出来当信号，再从正文
	// 和落库消息里删掉。
	if hasClarifyDone(out.Output) {
		out.ClarifyDone = true
		out.Output = stripClarifyDone(out.Output)
		stripClarifyFromMessage(out.MsgID)
	}
	if out.Output == "" || !hasRouteBlock(out.Output) {
		return out
	}
	out.Routes = parseRoutes(out.Output)
	out.Output = stripRouteTags(out.Output)
	stripRoutesFromMessage(out.MsgID)
	return out
}

// stripRoutesFromMessage 把一条已落库消息里的路由块删掉。
//
// RunTurn 落库时块还在正文里，所以这里必须改库，否则用户会在气泡里看到
// 引擎标记。做法是「读内容 → 删块 → 条件写回」：条件带上原内容，读与写
// 之间有别人改了这条消息（极少见）时就不写，留给下次重建。消息定稿后内容
// 不再变化，所以这不是一个会覆盖新结果的竞态。
func stripRoutesFromMessage(msgID int64) {
	stripTagFromMessage(msgID, blockfence.SchedWorkflowRoute, stripRouteTags)
}

// stripClarifyFromMessage 删掉落库消息里的入口澄清结束块。
func stripClarifyFromMessage(msgID int64) {
	stripTagFromMessage(msgID, blockfence.SchedClarifyDone, stripClarifyDone)
}

// stripTagFromMessage 把一条已落库消息里的某类引擎块删掉。
func stripTagFromMessage(msgID int64, name string, strip func(string) string) {
	if msgID <= 0 {
		return
	}
	var content string
	err := readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&content)
	if err != nil {
		return
	}
	// 落库时 json.Marshal 会把围栏/引号转义成 \uXXXX，块在原始串里找不到，
	// 必须解码成块之后再比。
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return
	}
	changed := false
	for i := range blocks {
		if blocks[i].Type != "text" || !blockHasSignal(blocks[i].Text, name) {
			continue
		}
		blocks[i].Text = strip(blocks[i].Text)
		changed = true
	}
	if !changed {
		return
	}
	raw, err := marshalBlocks(blocks, content)
	if err != nil {
		slog.Warn("workflow: marshal message for tag strip failed", "msg", msgID, "err", err)
		return
	}
	if _, err := writeExec(
		`UPDATE chat_history SET content = ? WHERE id = ? AND content = ?`,
		raw, msgID, content,
	); err != nil {
		slog.Warn("workflow: strip tag from message failed", "msg", msgID, "err", err)
	}
}

// blockHasSignal reports whether text carries a cb-schedule block naming name.
func blockHasSignal(text, name string) bool {
	if !strings.Contains(strings.ToLower(text), blockfence.ScheduleLanguage) {
		return false
	}
	for _, b := range blockfence.Scan(text, blockfence.ScheduleLanguage) {
		if b.Name == name {
			return true
		}
	}
	return false
}

// marshalBlocks 把改过的块写回信封形状（保留 metadata 等其它字段）。
// original 不是信封（空串等）时写成只含 blocks 的信封。
func marshalBlocks(blocks []model.ContentBlock, original string) (string, error) {
	newBlocks, err := json.Marshal(blocks)
	if err != nil {
		return "", err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(original), &top); err != nil || top == nil {
		top = map[string]json.RawMessage{}
	}
	top["blocks"] = newBlocks
	out, err := json.Marshal(top)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
