package workflow

import (
	"log/slog"
	"regexp"
	"strings"
)

// clarify.go 是「入口澄清」的协议（规格 9.5.1）。
//
// 入口节点开跑时先跟用户聊清楚，聊够了才往下走。判断「够了」靠模型在回复末尾
// 输出的结束标记——和路由标签同一套做法：引擎读它、用户看不到它。
//
// 为什么不用「用户点开始」按钮：工作流跑起来就是一条会话，让用户像聊天一样说
// 「可以开始了」最自然，也省掉一个只在等待态出现的按钮。

// maxClarifyRounds 是入口澄清的总轮次上限（含开场那一轮）。到顶强制收尾，
// 避免模型一直追问把运行卡死。
const maxClarifyRounds = 5

const clarifyDoneTagOpen = "<clawbench-clarify-done"

// clarifyDoneRe 接受 `/>` 与 `>` 两种收尾，模型两种都会写。
var clarifyDoneRe = regexp.MustCompile(`(?s)<clawbench-clarify-done\s*/?>`)

// hasClarifyDone 报告正文里有没有结束标记。
func hasClarifyDone(text string) bool {
	return strings.Contains(text, clarifyDoneTagOpen)
}

// stripClarifyDone 删除正文里的结束标记（含没闭合的半截），并收掉多余空白。
func stripClarifyDone(text string) string {
	if !strings.Contains(text, clarifyDoneTagOpen) {
		return text
	}
	out := clarifyDoneRe.ReplaceAllString(text, "")
	// 半截标签（没有 `>`）也要删：模型偶尔写到一半就结束了。
	if i := strings.Index(out, clarifyDoneTagOpen); i >= 0 {
		if j := strings.Index(out[i:], ">"); j >= 0 {
			out = out[:i] + out[i+j+1:]
		} else {
			out = out[:i]
		}
	}
	return strings.TrimRight(strings.TrimSpace(out), "\n")
}

// clarifyInstruction 是追加给入口节点的协议说明。
//
// last 表示这是最后一轮（已经问满）：要求它直接收尾，不再提问。
func clarifyInstruction(last bool) string {
	var b strings.Builder
	b.WriteString("这是本次运行开始前的需求澄清，你面对的是提出需求的人。")
	b.WriteString("\n- 先问清楚再动手：一次只问最关键的 2-3 个问题，不要一次列完，也不要自己替对方假设。")
	b.WriteString("\n- 每轮先用一两句话复述你已经确认的内容，再问还缺什么。")
	b.WriteString("\n- 信息够了（或对方说「可以开始了」）就停止提问，在回复末尾输出 ")
	b.WriteString(clarifyDoneTagOpen)
	b.WriteString("/>")
	b.WriteString("，然后给出结论：目标、范围、约束、明确不做什么。")
	b.WriteString("\n- 结论就是后续步骤看到的产出，写清楚，不要只写「已确认」。")
	if last {
		b.WriteString("\n- 这一轮必须收尾：不要再提问，直接给出结论并输出结束标记。")
	}
	return b.String()
}

// injectClarifyInstruction 给入口节点的提示词追加协议说明；已经写过的不重复追加。
func injectClarifyInstruction(prompt string, last bool) string {
	if strings.Contains(prompt, clarifyDoneTagOpen) {
		return prompt
	}
	return prompt + "\n\n" + clarifyInstruction(last)
}

// applyClarifyMaterial 把澄清结论写进运行输入：下游 {{input}} 和 {{prev}}
// 拿到的是同一份材料，不需要额外存一份「澄清文档」。
func applyClarifyMaterial(run *Run, output string) {
	if strings.TrimSpace(output) == "" {
		return
	}
	run.Input = output
	if err := setRunInput(run.ID, output); err != nil {
		slog.Warn("workflow: persist clarify material failed", "run", run.ID, "err", err)
	}
}

// clarifyMaterialFromManual 在轮次用完、模型还在追问时兜底：把用户说过的话
// 当作材料交给下游，而不是让整条运行失败。
func clarifyMaterialFromManual(manual string) string {
	if strings.TrimSpace(manual) == "" {
		return "（澄清轮次已用完，没有得到明确结论）"
	}
	return "澄清记录（轮次已用完，以下为用户在对话里给出的信息）：\n\n" + manual
}
