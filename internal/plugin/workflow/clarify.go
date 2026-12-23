package workflow

import (
	"regexp"
	"strings"
)

// clarify.go 只保留旧版入口澄清结束标记的识别与剥离（兼容旧图/旧消息）。
// 独立澄清协议与轮次上限已移除：旧图里的 clarify:true 在 normalize 时并入
// allowQuestion，按普通多轮提问处理。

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
