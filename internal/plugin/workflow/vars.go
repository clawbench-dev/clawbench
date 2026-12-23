package workflow

import (
	"fmt"
	"regexp"
	"strings"
)

// vars.go 是提示词变量替换（规格 11.3）。
//
//	{{input}}        运行输入，上限 8000
//	{{prev}}         所有「走了」的入边源节点最新产出，按节点 id 分段，每个 4000
//	{{step:节点id}}  指定节点最新非 stale 产出，4000
//
// 引用不存在的节点直接失败，不静默替换；超长截断并标注原文长度。

const (
	maxInputChars  = 8000
	maxStepChars   = 4000
	maxManualChars = 8000
)

// stepVarRe 匹配 {{step:节点id}}。节点 id 允许字母数字、下划线、连字符、点。
var stepVarRe = regexp.MustCompile(`\{\{\s*step:([^\s{}]+)\s*\}\}`)

// varResolver 提供变量取值。
type varResolver struct {
	idx   *graphIndex
	input string
	// outputs 是各节点「最新非 stale 产出」。
	outputs map[string]string
	// incoming 是本节点走了的入边（{{prev}} 用）。
	incoming []string
	// manual 是人工补充（打回意见 / 回答），单独一段拼在最后。
	manual string
}

// resolvePrompt 替换模板里的全部变量。
func resolvePrompt(tpl string, r varResolver) (string, error) {
	out := tpl
	seen := map[string]bool{}
	out = strings.ReplaceAll(out, "{{input}}", clipText(r.input, maxInputChars))
	out = strings.ReplaceAll(out, "{{ input }}", clipText(r.input, maxInputChars))

	// {{step:id}}：每个都要引用真实存在的节点。
	var bad []string
	for _, m := range stepVarRe.FindAllStringSubmatch(out, -1) {
		id := m[1]
		if _, ok := r.idx.byID[id]; !ok {
			if !seen[id] {
				bad = append(bad, id)
				seen[id] = true
			}
			continue
		}
		out = strings.ReplaceAll(out, m[0], clipText(r.outputs[id], maxStepChars))
	}
	if len(bad) > 0 {
		return "", fmt.Errorf("提示词引用了不存在的节点：%s", strings.Join(bad, ", "))
	}

	// {{prev}}：按走了的入边源节点分段。
	if strings.Contains(out, "{{prev}}") || strings.Contains(out, "{{ prev }}") {
		var sections []string
		for _, srcID := range r.incoming {
			body := clipText(r.outputs[srcID], maxStepChars)
			sections = append(sections, fmt.Sprintf("【%s】\n%s", nodeDisplayName(r.idx, srcID), body))
		}
		out = strings.ReplaceAll(out, "{{prev}}", strings.Join(sections, "\n\n"))
		out = strings.ReplaceAll(out, "{{ prev }}", strings.Join(sections, "\n\n"))
	}

	// 人工补充单独一段，只拼一次。
	if strings.TrimSpace(r.manual) != "" && !strings.Contains(out, r.manual) {
		out += "\n\n人工补充：\n" + clipText(r.manual, maxManualChars)
	}
	return out, nil
}

// clipText 截断超长文本并标注原文长度。
func clipText(s string, limit int) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + fmt.Sprintf("\n…（已截断，原文 %d 字符）", len(runes))
}
