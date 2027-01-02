package workflow

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// vars.go 是提示词变量替换（规格 11.3）。
//
//	{{input}}        运行输入，上限 8000
//	{{prev}}         所有「走了」的入边源节点最新产出，按节点 id 分段，每个 4000
//	{{step:节点id}}  指定节点最新一次成功的产出，4000
//	{{now}}          解析提示词时的本地时间（2006-01-02 15:04）
//	{{round}}        这个节点当前是第几轮（1 起；回边重新激活 +1）
//	{{trigger}}      这次运行怎么开始的（手动 / 定时触发）
//	{{project.path}} 这次运行所属项目的目录（绝对路径）
//
// 引用不存在的节点直接失败，不静默替换；超长截断并标注原文长度。

const (
	maxInputChars  = 8000
	maxStepChars   = 4000
	maxManualChars = 8000
)

// nowLayout 是 {{now}} 的日期时间格式（服务器本地时区）。
const nowLayout = "2006-01-02 15:04"

// stepVarRe 匹配 {{step:节点id}}。节点 id 允许字母数字、下划线、连字符、点。
var stepVarRe = regexp.MustCompile(`\{\{\s*step:([^\s{}]+)\s*\}\}`)

// varResolver 提供变量取值。
type varResolver struct {
	idx   *graphIndex
	input string
	// outputs 是各节点最新一次成功的产出。
	outputs map[string]string
	// incoming 是本节点走了的入边（{{prev}} 用）。
	incoming []string
	// manual 是人工补充（打回意见 / 回答），单独一段拼在最后。
	manual string
	// round 是节点当前轮次（1 起，{{round}} 用）。
	round int
	// trigger 是运行触发方式（manual / cron，{{trigger}} 用）。
	trigger string
	// projectPath 是运行所属项目的目录（{{project.path}} 用）。
	projectPath string
	// now 是解析提示词时的时刻（{{now}} 用）。
	now time.Time
}

// triggerLabel 把触发方式翻成提示词里的白话（{{trigger}} 用）。
func triggerLabel(t string) string {
	switch t {
	case TriggerCron:
		return "定时触发"
	case TriggerManual:
		return "手动"
	default:
		return t
	}
}

// weekdayLabels 是 {{now}} 里附带的星期名（Go 的 1=Monday）。
var weekdayLabels = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// resolvePrompt 替换模板里的全部变量。
func resolvePrompt(tpl string, r varResolver) (string, error) {
	out := resolvePromptTimeVars(tpl, r)
	out = resolvePromptRunVars(out, r)
	if bad := missingStepRefs(out, r); len(bad) > 0 {
		// 只回节点 id：外面包成「原因代码:细节」，界面按语言翻成整句。
		return "", fmt.Errorf("%s", strings.Join(bad, ", "))
	}
	out = replaceStepVars(out, r)
	if strings.TrimSpace(r.manual) != "" && !strings.Contains(out, r.manual) {
		out += "\n\n人工补充：\n" + clipText(r.manual, maxManualChars)
	}
	return out, nil
}

// resolvePromptTimeVars 替换 {{input}} 与 {{now}}（时间相关，需要解析模板这一刻的值）。
func resolvePromptTimeVars(tpl string, r varResolver) string {
	out := tpl
	out = strings.ReplaceAll(out, "{{input}}", clipText(r.input, maxInputChars))
	out = strings.ReplaceAll(out, "{{ input }}", clipText(r.input, maxInputChars))

	// {{now}}：解析提示词这一刻的服务器本地时间，带星期（写日报、按日期归档用）。
	if strings.Contains(out, "{{now}}") || strings.Contains(out, "{{ now }}") {
		now := r.now
		if now.IsZero() {
			now = clockNow()
		}
		stamp := now.Format(nowLayout) + " " + weekdayLabels[now.Weekday()]
		out = strings.ReplaceAll(out, "{{now}}", stamp)
		out = strings.ReplaceAll(out, "{{ now }}", stamp)
	}
	return out
}

// resolvePromptRunVars 替换 {{round}} {{trigger}} {{project.path}}。
func resolvePromptRunVars(out string, r varResolver) string {
	// {{round}}：这个节点当前第几轮（1 起，被回边重新激活/打回后变 2、3…）。
	if strings.Contains(out, "{{round}}") || strings.Contains(out, "{{ round }}") {
		round := r.round
		if round < 1 {
			round = 1
		}
		out = strings.ReplaceAll(out, "{{round}}", strconv.Itoa(round))
		out = strings.ReplaceAll(out, "{{ round }}", strconv.Itoa(round))
	}

	// {{trigger}}：这次运行怎么开始的（手动 / 定时触发）。
	if strings.Contains(out, "{{trigger}}") || strings.Contains(out, "{{ trigger }}") {
		label := triggerLabel(r.trigger)
		out = strings.ReplaceAll(out, "{{trigger}}", label)
		out = strings.ReplaceAll(out, "{{ trigger }}", label)
	}

	// {{project.path}}：运行所属项目的目录。
	if strings.Contains(out, "{{project.path}}") || strings.Contains(out, "{{ project.path }}") {
		out = strings.ReplaceAll(out, "{{project.path}}", r.projectPath)
		out = strings.ReplaceAll(out, "{{ project.path }}", r.projectPath)
	}
	return out
}

// missingStepRefs 找出引用了不存在节点的 {{step:id}}（去重、保序）。
func missingStepRefs(out string, r varResolver) []string {
	var bad []string
	seen := map[string]bool{}
	for _, m := range stepVarRe.FindAllStringSubmatch(out, -1) {
		id := m[1]
		if _, ok := r.idx.byID[id]; ok || seen[id] {
			continue
		}
		seen[id] = true
		bad = append(bad, id)
	}
	return bad
}

// replaceStepVars 替换每个引用真实节点的 {{step:id}}。
func replaceStepVars(out string, r varResolver) string {
	for _, m := range stepVarRe.FindAllStringSubmatch(out, -1) {
		id := m[1]
		if _, ok := r.idx.byID[id]; !ok {
			continue
		}
		out = strings.ReplaceAll(out, m[0], clipText(r.outputs[id], maxStepChars))
	}
	// {{prev}}：按走了的入边源节点分段。
	if strings.Contains(out, "{{prev}}") || strings.Contains(out, "{{ prev }}") {
		sections := make([]string, 0, len(r.incoming))
		for _, srcID := range r.incoming {
			body := clipText(r.outputs[srcID], maxStepChars)
			sections = append(sections, fmt.Sprintf("【%s】\n%s", nodeDisplayName(r.idx, srcID), body))
		}
		out = strings.ReplaceAll(out, "{{prev}}", strings.Join(sections, "\n\n"))
		out = strings.ReplaceAll(out, "{{ prev }}", strings.Join(sections, "\n\n"))
	}
	return out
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

// graphUsesInput 报告这张图里有没有节点用到了本次运行输入（{{input}}）。
//
// 手动运行点「运行」时靠它决定要不要弹输入框：没有任何节点用到 input，
// 输入填了也没处去，直接开跑。范围是**任意节点**（不只是入口节点），与
// resolvePrompt 替换变量的范围一致（{{input}} 与 {{ input }} 两种写法）。
func graphUsesInput(g Graph) bool {
	for _, n := range g.Nodes {
		if strings.Contains(n.Prompt, "{{input}}") || strings.Contains(n.Prompt, "{{ input }}") {
			return true
		}
	}
	return false
}

// checkGraphVariables 校验提示词里引用的节点变量在运行时取不取得到值。
//
// 三条都拦运行（都是「运行时一定拿到空串或直接失败」）：
//  1. {{step:某个 id}} 指向图里不存在的节点 —— 运行时 resolvePrompt 会报
//     prompt_var_missing 直接失败；
//  2. {{prev}} 写在入口节点（没有入边）—— 入口没有上一步，拼出来是空的；
//  3. {{step:id}} 引用的节点不是这一步的上游 —— 永远取不到它的产出。
//
// 上游按「从 x 沿有向边能走到本节点」判定（含 x == 本节点：回边场景下自己上一轮
// 的产出可以引用）。图本身结构不合法（端点悬空、重复 id）时只报第 1 条里
// 确定不存在的引用，不猜上游关系。
func checkGraphVariables(g Graph) []Issue {
	idx := newNodeIndex(g)
	var issues []Issue
	for i := range g.Nodes {
		n := &g.Nodes[i]
		// 节点一律写「名称（id）」：用户认名称，排查认 id。
		self := nodeRef(g, n.ID)
		add := func(format string, args ...any) {
			issues = append(issues, Issue{NodeID: n.ID, Kind: IssueKindConfig, Message: fmt.Sprintf(format, args...)})
		}
		if strings.Contains(n.Prompt, "{{prev}}") || strings.Contains(n.Prompt, "{{ prev }}") {
			if len(idx.in[n.ID]) == 0 {
				add("节点%s是入口节点，没有上一步，{{prev}} 会是空的", self)
			}
		}
		seen := map[string]bool{}
		for _, m := range stepVarRe.FindAllStringSubmatch(n.Prompt, -1) {
			id := m[1]
			if seen[id] {
				continue
			}
			seen[id] = true
			if _, ok := idx.byID[id]; !ok {
				add("节点%s的提示词引用了不存在的节点：%s", self, id)
				continue
			}
			// 从被引用的节点出发能不能走到这一步；走到说明它是上游（含自己）。
			if !idx.reachableFrom(id)[n.ID] {
				add("节点%s的提示词引用了不在它前面的节点：%s", self, nodeRef(g, id))
			}
		}
	}
	return issues
}
