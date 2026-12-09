package confirm

import (
	"encoding/json"
	"net/http"
	"strings"

	"clawbench/internal/model"
)

// maxDetailRunes 控制弹窗里一行描述的长度；太长用户读不完，等于没写。
const maxDetailRunes = 120

// taskLookup 由 main 注入为 service.GetTaskByID。用函数变量而不是直接引用
// service：describe 只是装饰，任何查询失败都必须退化成「任务 #id」，
// 绝不能把危险动作的拦截变成一次可能 panic 的数据库调用。
var taskLookup func(id int64) (*model.ScheduledTask, error)

// SetTaskLookup 由 main 在启动时调用，注入任务查询。
func SetTaskLookup(fn func(id int64) (*model.ScheduledTask, error)) {
	taskLookup = fn
}

// mcpServerNamesLookup 由 main 注入，返回当前配置里的 MCP 服务名。
// 与 taskLookup 同理：查不到只是描述不够好，绝不能挡住弹窗。
var mcpServerNamesLookup func() []string

// SetMCPServerNamesLookup 由 main 在启动时调用，注入 MCP 服务名查询。
func SetMCPServerNamesLookup(fn func() []string) {
	mcpServerNamesLookup = fn
}

// Describe 生成弹窗里「动的是哪个」那段人话。
//
// 设计里说得很清楚：弹窗只写「AI 想删除任务」等于没确认，用户只能闭眼点允许。
// 所以这里尽量把对象名字拼出来；查不到名字时退回给 id，至少告诉用户是哪一个。
//
// 读取失败**不能**挡住弹窗：查不到名字只是描述不够好，拦不拦是另一回事。
// 任何一步出错都继续往下拼，最后返回已经拼出来的部分。
func Describe(rule Rule, r *http.Request) string {
	var parts []string
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/tasks/"):
		id := shortID(r.URL.Path)
		if id != "" {
			parts = append(parts, describeTask(parseInt64(id), id))
		}
	case r.URL.Path == "/api/agents":
		if agent := peekAgent(r); agent != nil {
			parts = append(parts, "智能体「"+agent.Name+"」")
		}
	case r.URL.Path == "/api/mail/send":
		parts = append(parts, describeMailSend(r)...)
	case r.URL.Path == "/api/config":
		parts = append(parts, describeConfig(r)...)
	}
	if rule.Describe != nil {
		if extra := rule.Describe(r); extra != "" {
			parts = append(parts, extra)
		}
	}
	return truncate(strings.Join(nonEmpty(parts), " · "), maxDetailRunes)
}

// describeTask 查任务名与触发条件；查不到时退回 id。
func describeTask(id int64, raw string) string {
	if taskLookup != nil && id > 0 {
		if t, err := taskLookup(id); err == nil && t != nil {
			return "任务「" + t.Name + "」" + describeSchedule(t)
		}
	}
	return "任务 #" + raw
}

// describeSchedule 把任务的触发条件翻成人话；拿不到能解释的形式就原样给 cron。
func describeSchedule(t *model.ScheduledTask) string {
	switch t.TriggerMode {
	case "event":
		return "（仓库事件触发：" + t.EventTypes + "）"
	case "email":
		return "（邮件触发）"
	}
	if human := HumanizeCron(t.CronExpr); human != "" {
		return "，触发时间：" + human
	}
	if t.CronExpr != "" {
		return "（cron " + t.CronExpr + "）"
	}
	return ""
}

// peekAgent 从请求体里读出智能体 id 并查名字。读不到返回 nil，
// 弹窗照常显示，只是没有名字。
func peekAgent(r *http.Request) *model.Agent {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return nil
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.ID == "" {
		return nil
	}
	return model.GetAgent(req.ID)
}

// describeConfig 在改配置时列出 MCP 服务的增删。
//
// 改配置是整段替换 mcp.servers，没列出的服务会被删掉——只说「各项服务配置」
// 用户根本不知道会少哪个，所以这里把差量写出来。
func describeConfig(r *http.Request) []string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return []string{"各项服务配置"}
	}
	var req struct {
		MCP struct {
			Servers []struct {
				Name string `json:"name"`
			} `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return []string{"各项服务配置"}
	}
	// 请求里没带 mcp.servers，说明改的是别的东西，按原样描述。
	if req.MCP.Servers == nil {
		return []string{"各项服务配置"}
	}

	newNames := make([]string, 0, len(req.MCP.Servers))
	for _, s := range req.MCP.Servers {
		if s.Name != "" {
			newNames = append(newNames, s.Name)
		}
	}
	var oldNames []string
	if mcpServerNamesLookup != nil {
		oldNames = mcpServerNamesLookup()
	}

	added, removed := diffNames(oldNames, newNames)
	var parts []string
	switch {
	case len(added) == 0 && len(removed) == 0:
		parts = append(parts, "MCP 服务列表无变化")
	default:
		if len(added) > 0 {
			parts = append(parts, "新增 MCP 服务："+strings.Join(added, "、"))
		}
		if len(removed) > 0 {
			parts = append(parts, "删除 MCP 服务："+strings.Join(removed, "、"))
		}
	}
	return parts
}

// diffNames 返回新增与删除的名字，保持各自输入顺序。
func diffNames(oldNames, newNames []string) (added, removed []string) {
	oldSet := make(map[string]bool, len(oldNames))
	for _, n := range oldNames {
		oldSet[n] = true
	}
	newSet := make(map[string]bool, len(newNames))
	for _, n := range newNames {
		newSet[n] = true
	}
	for _, n := range newNames {
		if !oldSet[n] {
			added = append(added, n)
		}
	}
	for _, n := range oldNames {
		if !newSet[n] {
			removed = append(removed, n)
		}
	}
	return added, removed
}

// describeMailSend 读出收件人与主题——判断错收不回来的正是这两样。
func describeMailSend(r *http.Request) []string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return nil
	}
	var req struct {
		To      []string `json:"to"`
		Subject string   `json:"subject"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil
	}
	var parts []string
	if len(req.To) > 0 {
		parts = append(parts, "收件人："+strings.Join(req.To, "、"))
	}
	if req.Subject != "" {
		parts = append(parts, "主题："+req.Subject)
	}
	return parts
}

func nonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…"
}

func parseInt64(s string) int64 {
	var v int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		v = v*10 + int64(c-'0')
	}
	return v
}
