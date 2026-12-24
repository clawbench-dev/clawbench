package workflow

import (
	"strings"

	"clawbench/internal/blockfence"
)

// clarify.go：入口澄清结束标记的识别与剥离（clarity 化节点结束时的信号）。
//
// 结束标记是引擎私有调度块（cb-schedule 围栏 + JSON）：{"schedule":"clarify-done"}。
// 旧的 <clawbench-clarify-done/> 标签已整体删除，不再识别。

// hasClarifyDone 报告正文里有没有澄清结束块（不看 data 是否有效：引擎标记
// 按 fail-closed 处理）。
func hasClarifyDone(text string) bool {
	return blockHasSignal(text, blockfence.SchedClarifyDone)
}

// stripClarifyDone 删除正文里的澄清结束块，并收掉多余空白。
func stripClarifyDone(text string) string {
	if !hasClarifyDone(text) {
		return text
	}
	out := blockfence.Replace(text, blockfence.ScheduleLanguage, func(b blockfence.Block) bool {
		return b.Name == blockfence.SchedClarifyDone
	}, func(blockfence.Block) string { return "" })
	return strings.TrimSpace(out)
}
