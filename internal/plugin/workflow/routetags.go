package workflow

import (
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"

	"clawbench/internal/model"
)

// routes.go 把「路由标签」接到边判定上（规格 8.2）：
//
//   - 出边里有 route 条件的节点，提示词末尾追加一段「可选标签」；
//   - 回合结束后从最终正文里解析 <clawbench-route value="x"/>，填进 nodeOutcome.Routes；
//   - 标签是给引擎读的，气泡正文里不能留：落库后把标签从正文块里删掉。
//
// 解析放宽到单引号和无引号，理由见 routeTagRe 的注释。

const routeTagOpen = "<clawbench-route"

// routeTagRe 匹配一个完整标签。value 的双引号、单引号、无引号都接受：
// 模型经常把引号写成单引号，中文输出里还会直接省掉。
var routeTagRe = regexp.MustCompile(`(?s)<clawbench-route\s+value\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"/>]+))\s*/>`)

// routePrompt 是一条「条件提示词」出边的注入信息：用户写的条件 + 隐藏标签值
// （用边 id，用户看不到）。
type routePrompt struct {
	edgeID    string
	condition string
}

// routeSpec 是注入给模型的路由说明素材：旧版 route 标签 + 新版条件提示词。
type routeSpec struct {
	labels  []string
	prompts []routePrompt
}

func (s routeSpec) empty() bool { return len(s.labels) == 0 && len(s.prompts) == 0 }

// routeLabels 收集节点出边上的全部路由条件（按出边顺序）。
func (e *engine) routeLabels(nodeID string) routeSpec {
	var spec routeSpec
	seen := map[string]bool{}
	for _, edge := range e.idx.out[nodeID] {
		switch edge.Condition.Type {
		case ConditionRoute:
			for _, v := range edge.Condition.Values {
				if v == "" || seen[v] {
					continue
				}
				seen[v] = true
				spec.labels = append(spec.labels, v)
			}
		case ConditionPrompt:
			cond := strings.TrimSpace(edge.Condition.Prompt)
			if cond == "" {
				continue
			}
			spec.prompts = append(spec.prompts, routePrompt{edgeID: edge.ID, condition: cond})
		}
	}
	return spec
}

// injectRouteLabels 在有路由条件时给提示词追加一段说明；已经写过的不重复追加。
func injectRouteLabels(prompt string, spec routeSpec) string {
	if spec.empty() || strings.Contains(prompt, routeTagOpen) {
		return prompt
	}
	return prompt + "\n\n" + routeInstruction(spec)
}

// routeInstruction 是追加给模型的说明。
func routeInstruction(spec routeSpec) string {
	var b strings.Builder
	if len(spec.prompts) > 0 {
		b.WriteString("完成这一步后，根据结果在回复末尾输出对应的标记（只输出命中的那个；都不满足就不输出）：\n")
		for _, p := range spec.prompts {
			b.WriteString("- 如果：")
			b.WriteString(p.condition)
			b.WriteString(" → ")
			b.WriteString(`<clawbench-route value="`)
			b.WriteString(p.edgeID)
			b.WriteString(`"/>`)
			b.WriteString("\n")
		}
	}
	if len(spec.labels) > 0 {
		if len(spec.prompts) > 0 {
			b.WriteString("其他可选标签：")
		} else {
			b.WriteString("可选标签：")
		}
		b.WriteString(strings.Join(spec.labels, " / "))
		b.WriteString("\n完成这一步后，在回复末尾输出一个标签，例如 ")
		b.WriteString(`<clawbench-route value="`)
		b.WriteString(spec.labels[0])
		b.WriteString(`"/>`)
	}
	return strings.TrimRight(b.String(), "\n")
}

// parseRoutes 从正文里解析全部标签，去重（保持首次出现顺序）。
func parseRoutes(text string) []string {
	if !strings.Contains(text, routeTagOpen) {
		return nil
	}
	var routes []string
	seen := map[string]bool{}
	for _, m := range routeTagRe.FindAllStringSubmatch(text, -1) {
		v := strings.TrimSpace(firstNonEmpty(m[1:]))
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		routes = append(routes, v)
	}
	return routes
}

// stripRouteTags 删除正文里的全部标签，并收掉因此留下的空白。
// 不完整的标签（没有闭合的 `/>`）也一并删掉：它们不能被用户看到。
func stripRouteTags(text string) string {
	if !strings.Contains(text, routeTagOpen) {
		return text
	}
	out := routeTagRe.ReplaceAllString(text, "")
	for strings.Contains(out, routeTagOpen) {
		i := strings.Index(out, routeTagOpen)
		j := strings.Index(out[i:], "/>")
		if j < 0 {
			out = out[:i]
			break
		}
		out = out[:i] + out[i+j+2:]
	}
	out = strings.TrimSpace(out)
	return strings.TrimRight(out, "\n")
}

// cleanNodeOutput 是 agent 节点写回前的统一收尾：解析标签填进 Routes、从产出
// 里删掉标签、再把落库消息里的标签抹掉（气泡正文不该出现引擎标记）。
func (e *engine) cleanNodeOutput(out nodeOutcome) nodeOutcome {
	// 入口澄清的结束标记和路由标签一样是引擎标记：先读出来当信号，再从正文
	// 和落库消息里删掉。
	if hasClarifyDone(out.Output) {
		out.ClarifyDone = true
		out.Output = stripClarifyDone(out.Output)
		stripClarifyFromMessage(out.MsgID)
	}
	if out.Output == "" || !strings.Contains(out.Output, routeTagOpen) {
		return out
	}
	out.Routes = parseRoutes(out.Output)
	out.Output = stripRouteTags(out.Output)
	stripRoutesFromMessage(out.MsgID)
	return out
}

// stripRoutesFromMessage 把一条已落库消息里的标签删掉。
//
// RunTurn 落库时标签还在正文里，所以这里必须改库，否则用户会在气泡里看到
// 引擎标记。做法是「读内容 → 删标签 → 条件写回」：条件带上原内容，读与写
// 之间有别人改了这条消息（极少见）时就不写，留给下次重建。消息定稿后内容
// 不再变化，所以这不是一个会覆盖新结果的竞态。
func stripRoutesFromMessage(msgID int64) {
	stripTagFromMessage(msgID, routeTagOpen, stripRouteTags)
}

// stripClarifyFromMessage 删掉落库消息里的入口澄清结束标记。
func stripClarifyFromMessage(msgID int64) {
	stripTagFromMessage(msgID, clarifyDoneTagOpen, stripClarifyDone)
}

// stripTagFromMessage 把一条已落库消息里的某类引擎标记删掉。
func stripTagFromMessage(msgID int64, tagOpen string, strip func(string) string) {
	if msgID <= 0 {
		return
	}
	var content string
	err := readDB().QueryRow(`SELECT content FROM chat_history WHERE id = ?`, msgID).Scan(&content)
	if err != nil {
		return
	}
	// 不能先对原始 JSON 做 Contains：落库时 `json.Marshal` 会把 `<` `>` 转成
	// `\u003c` / `\u003e`，标记在原始串里根本找不到。解码成块之后再比。
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return
	}
	changed := false
	for i := range blocks {
		if blocks[i].Type != "text" || !strings.Contains(blocks[i].Text, tagOpen) {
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

// marshalBlocks 把改过的块写回原来的信封形状（保留 metadata 等其它字段）。
// 旧数据是裸数组，就还回裸数组。
func marshalBlocks(blocks []model.ContentBlock, original string) (string, error) {
	newBlocks, err := json.Marshal(blocks)
	if err != nil {
		return "", err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(original), &top); err == nil {
		top["blocks"] = newBlocks
		out, err := json.Marshal(top)
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	return string(newBlocks), nil
}

func firstNonEmpty(vals []string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
