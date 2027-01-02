//nolint:goconst // JSON response field names are domain strings, not config constants
package confirm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"

	"clawbench/internal/model"
)

// maxDetailRunes 控制弹窗正文的长度上限。弹窗现在按 Markdown 渲染并可滚动，
// 所以正文给足（技能正文、记忆内容要能整段看完）；这个值只防止一次异常请求把
// 卡片撑成一个巨大的文档。它曾是 120（一行预览），那会把 Markdown 截在中间。
const maxDetailRunes = 8000

// describeStartChat 生成「启动单聊会话」的确认说明：会话名与（若有）指定的专家。
// 读不到请求体就返回空串，弹窗退回方法+路径。
func describeStartChat(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil || len(raw) == 0 {
		return ""
	}
	var body struct {
		Title   string `json:"title"`
		AgentID string `json:"agentId"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	parts := make([]string, 0, 2)
	if name := strings.TrimSpace(body.Title); name != "" {
		parts = append(parts, "会话「"+name+"」")
	} else {
		parts = append(parts, "新会话")
	}
	if id := strings.TrimSpace(body.AgentID); id != "" {
		label := id
		if a := model.GetAgent(id); a != nil && a.Name != "" {
			label = a.Name
		}
		parts = append(parts, "专家「"+label+"」")
	}
	return strings.Join(parts, " · ")
}

// workflowNameLookup 由 main 注入：按工作流 id 查显示名。查不到只是描述不够好，
// 绝不能挡住弹窗（与 taskLookup 同理）。
var workflowNameLookup func(id string) (string, bool)

// SetWorkflowNameLookup 由 main 在启动时调用，注入工作流名称查询。
func SetWorkflowNameLookup(fn func(id string) (string, bool)) {
	if fn != nil {
		workflowNameLookup = fn
	}
}

// describeWorkflowRun 生成「运行工作流」的确认说明：路径 /api/workflows/{id}/run
// 里的 id 查名字，查不到退回 id。
func describeWorkflowRun(r *http.Request) string {
	rest := strings.TrimPrefix(r.URL.Path, "/api/workflows/")
	id, sub, _ := strings.Cut(rest, "/")
	if id == "" || sub != "run" {
		return ""
	}
	if workflowNameLookup != nil {
		if name, ok := workflowNameLookup(id); ok && name != "" {
			return "工作流「" + name + "」"
		}
	}
	return "工作流 " + id
}

// taskLookup 由 main 注入为 service.GetTaskByID。用函数变量而不是直接引用
// service：describe 只是装饰，任何查询失败都必须退化成「任务 #id」，
// 绝不能把危险动作的拦截变成一次可能 panic 的数据库调用。
var taskLookup func(id int64) (*model.ScheduledTask, error)

// SetTaskLookup 由 main 在启动时调用，注入任务查询。
func SetTaskLookup(fn func(id int64) (*model.ScheduledTask, error)) {
	taskLookup = fn
}

// todoTitleLookup 由 main 注入，按 id 查待办标题。与 taskLookup 同理：
// 查不到只是描述不够好，绝不能挡住弹窗。
var todoTitleLookup func(id int64) (string, error)

// SetTodoTitleLookup 由 main 在启动时调用，注入待办标题查询。
func SetTodoTitleLookup(fn func(id int64) (string, error)) {
	todoTitleLookup = fn
}

// memorySubjectLookup 由 main 注入，按 id 查记忆的主题（标题）。与 taskLookup
// 同理：查不到只是描述不够好，绝不能挡住弹窗。
var memorySubjectLookup func(id string) (string, bool)

// SetMemorySubjectLookup 由 main 在启动时调用，注入记忆主题查询。
func SetMemorySubjectLookup(fn func(id string) (string, bool)) {
	memorySubjectLookup = fn
}

// mcpServerNamesLookup 由 main 注入，返回当前配置里的 MCP 服务名。
// 与 taskLookup 同理：查不到只是描述不够好，绝不能挡住弹窗。
var mcpServerNamesLookup func() []string

// SetMCPServerNamesLookup 由 main 在启动时调用，注入 MCP 服务名查询。
func SetMCPServerNamesLookup(fn func() []string) {
	mcpServerNamesLookup = fn
}

// mcpToolSwitchesLookup 由 main 注入：当前生效的内置工具开关（工具名 → 是否启用），
// 缺失时返回 nil。PUT /api/mcp/tools 是整表替换，弹窗要跟它做差分才知道这次到底动
// 了哪个开关（见 describeMCPToolSwitches）。与 taskLookup 同理：查不到只是描述不够好，
// 绝不能挡住弹窗。
var mcpToolSwitchesLookup func() map[string]bool

// SetMCPToolSwitchesLookup 由 main 在启动时调用，注入内置工具开关快照。
func SetMCPToolSwitchesLookup(fn func() map[string]bool) {
	mcpToolSwitchesLookup = fn
}

// kbCollectionLookup / kbDocumentLookup 由 main 注入，返回知识库与文档的显示名。
// 与 taskLookup 同理：查不到只是描述不够好，绝不能挡住弹窗。
var (
	kbCollectionLookup func(id int64) (string, bool)
	kbDocumentLookup   func(id int64) (string, bool)
)

// portMappingLookup 由 main 注入，按 localPort 查一条端口映射。
// 与 taskLookup 同理：查不到只是描述不够好，绝不能挡住弹窗。
var portMappingLookup func(localPort int) (model.ForwardedPort, bool)

// SetPortMappingLookup 由 main 在启动时调用，注入端口映射查询。
func SetPortMappingLookup(fn func(localPort int) (model.ForwardedPort, bool)) {
	if fn != nil {
		portMappingLookup = fn
	}
}

// SetKBCollectionLookup 由 main 在启动时调用，注入知识库名称查询。
func SetKBCollectionLookup(fn func(id int64) (string, bool)) {
	kbCollectionLookup = fn
}

// SetKBDocumentLookup 由 main 在启动时调用，注入文档标题查询。
func SetKBDocumentLookup(fn func(id int64) (string, bool)) {
	kbDocumentLookup = fn
}

// Describe 生成弹窗里「动的是哪个」那段人话。
//
// 设计里说得很清楚：弹窗只写「AI 想删除任务」等于没确认，用户只能闭眼点允许。
// 所以这里尽量把对象名字拼出来；查不到名字时退回给 id，至少告诉用户是哪一个。
//
// 读取失败**不能**挡住弹窗：查不到名字只是描述不够好，拦不拦是另一回事。
// 任何一步出错都继续往下拼，最后返回已经拼出来的部分。
func Describe(rule Rule, r *http.Request) string { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	var parts []string
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/tasks/"):
		id := shortID(r.URL.Path)
		if id != "" {
			parts = append(parts, describeTask(parseInt64(id), id))
		}
	case r.URL.Path == "/api/agents":
		if agent := peekAgent(r); agent != nil {
			parts = append(parts, "专家「"+agent.Name+"」")
		}
	case r.URL.Path == "/api/harnesses":
		if d := describeHarness(r); d != "" {
			parts = append(parts, d)
		}
	case r.URL.Path == "/api/mail/send":
		parts = append(parts, describeMailSend(r)...)
	case r.URL.Path == "/api/config":
		parts = append(parts, describeConfig(r)...)
	case strings.HasPrefix(r.URL.Path, "/api/kb/"):
		parts = append(parts, describeKB(r)...)
	case r.URL.Path == "/api/proxy/ports":
		if d := describePortMapping(r); d != "" {
			parts = append(parts, d)
		}
	case r.URL.Path == "/api/proxy/lan-scan":
		if d := describeLanScan(r); d != "" {
			parts = append(parts, d)
		}
	case r.URL.Path == "/api/connections/scan":
		if d := describeConnectionScan(r); d != "" {
			parts = append(parts, d)
		}
	case strings.HasPrefix(r.URL.Path, "/api/todos/"):
		id := shortID(r.URL.Path)
		if id != "" {
			parts = append(parts, describeTodo(parseInt64(id), id))
		}
	case strings.HasPrefix(r.URL.Path, "/api/self-improve/memory"):
		if d := describeMemoryWrite(r); d != "" {
			parts = append(parts, d)
		}
	}
	if rule.Describe != nil {
		if extra := rule.Describe(r); extra != "" {
			parts = append(parts, extra)
		}
	}
	return truncate(strings.Join(nonEmpty(parts), " · "), maxDetailRunes)
}

// describeKB 生成知识库类危险动作的「动的是哪个」：库名、文档名或路径。
//
// 知识库的对象 id 在查询串（?id=）或请求体里，不像任务那样在路径上，所以
// shortID 取不到，要各自读。查不到名字时退回 id，绝不挡住弹窗。
func describeKB(r *http.Request) []string {
	var parts []string
	var body map[string]any
	if raw, err := readAndRestoreBody(r); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	// 集合接口：id 在查询串，新建时名字在请求体。
	if r.URL.Path == "/api/kb/collections" {
		if id := queryID(r); id > 0 {
			parts = append(parts, kbCollectionLabel(id))
		} else if name, _ := body["name"].(string); strings.TrimSpace(name) != "" {
			parts = append(parts, "知识库「"+strings.TrimSpace(name)+"」")
		}
		return parts
	}
	// 文档接口：id 在查询串；加文件时给的是路径；跨库移动/重建给的是库 id。
	if id := queryID(r); id > 0 {
		parts = append(parts, kbDocumentLabel(id))
	}
	if p, _ := body["path"].(string); strings.TrimSpace(p) != "" {
		parts = append(parts, "文件「"+path.Base(strings.TrimSpace(p))+"」")
	}
	if u, _ := body["url"].(string); strings.TrimSpace(u) != "" {
		parts = append(parts, "链接「"+truncate(strings.TrimSpace(u), 60)+"」")
	}
	if cid, ok := body["collection_id"].(float64); ok && cid > 0 {
		parts = append(parts, kbCollectionLabel(int64(cid)))
	}
	return parts
}

// queryID 取查询串里的 id；不是正整数时返回 0。
func queryID(r *http.Request) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get("id"))
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func kbCollectionLabel(id int64) string {
	if kbCollectionLookup != nil {
		if name, ok := kbCollectionLookup(id); ok && name != "" {
			return "知识库「" + name + "」"
		}
	}
	return "知识库 #" + strconv.FormatInt(id, 10)
}

func kbDocumentLabel(id int64) string {
	if kbDocumentLookup != nil {
		if title, ok := kbDocumentLookup(id); ok && title != "" {
			return "文档「" + title + "」"
		}
	}
	return "文档 #" + strconv.FormatInt(id, 10)
}

// describeTodo 查待办标题；查不到时退回 id。
func describeTodo(id int64, raw string) string {
	if todoTitleLookup != nil && id > 0 {
		if title, err := todoTitleLookup(id); err == nil && title != "" {
			return "待办「" + title + "」"
		}
	}
	return "待办 #" + raw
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

// peekAgent 从请求体里读出专家 id 并查名字。读不到返回 nil，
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

// describeHarness 说清这次 PATCH 改的是哪个智能体运行框架、动了哪几样。
//
// 弹窗只写「AI 想修改智能体运行框架配置」等于没说：改的是哪一台、改的是预算
// 还是启动命令，用户点「允许」前必须看得到。查不到名字退回 id（与 peekAgent
// 同理：查不到只是描述不够好，绝不挡住弹窗）。
func describeHarness(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return ""
	}
	var req struct {
		ID          string             `json:"id"`
		Name        *string            `json:"name"`
		AcpCmd      *string            `json:"acp_command"`
		ToolBudgets *model.ToolBudgets `json:"tool_budgets"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.ID == "" {
		return ""
	}
	label := "智能体运行框架 #" + req.ID
	if h := model.GetHarness(req.ID); h != nil && h.Name != "" {
		label = "智能体运行框架「" + h.Name + "」"
	}
	var what []string
	if req.Name != nil {
		what = append(what, "名称")
	}
	if req.AcpCmd != nil {
		what = append(what, "启动命令")
	}
	if req.ToolBudgets != nil {
		what = append(what, "工具预算（同一框架下所有专家共用）")
	}
	if len(what) == 0 {
		return label
	}
	return label + "：" + strings.Join(what, "、")
}

// describeConfig 在改配置时列出具体改的是哪一段。
//
// 只说「各项服务配置」用户根本不知道会动什么：MCP 服务是整段替换（没列出
// 的会被删），身份与技能也会从同一个接口写进来。所以这里按请求体里出现的
// 段分别描述，能说清数量与对象名的就说清。
func describeConfig(r *http.Request) []string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return []string{"各项服务配置"}
	}
	var req struct {
		MCP *struct {
			Servers *[]struct {
				Name string `json:"name"`
			} `json:"servers"`
		} `json:"mcp"`
		User *struct {
			Nickname *string `json:"nickname"`
			Profile  *string `json:"profile"`
		} `json:"user"`
		Skills *struct {
			Dirs  *[]string `json:"dirs"`
			Repos *[]struct {
				URL string `json:"url"`
			} `json:"repos"`
		} `json:"skills"`
		DefaultAgent *string `json:"default_agent"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return []string{"各项服务配置"}
	}

	var parts []string
	if req.User != nil {
		parts = append(parts, describeUser(req.User.Nickname, req.User.Profile)...)
	}
	if req.Skills != nil {
		if req.Skills.Dirs != nil {
			parts = append(parts, fmt.Sprintf("技能目录：%d 个", len(*req.Skills.Dirs)))
		}
		if req.Skills.Repos != nil {
			parts = append(parts, fmt.Sprintf("技能仓库：%d 个", len(*req.Skills.Repos)))
		}
	}
	if req.DefaultAgent != nil {
		parts = append(parts, "默认专家改为「"+*req.DefaultAgent+"」")
	}
	if req.MCP != nil && req.MCP.Servers != nil {
		parts = append(parts, describeMCPServers(*req.MCP.Servers)...)
	}
	if len(parts) == 0 {
		return []string{"各项服务配置"}
	}
	return parts
}

// describeUser 只报「改了什么」，不回显自我介绍正文（可能很长，也可能含隐私）。
func describeUser(nickname, profile *string) []string {
	var parts []string
	if nickname != nil {
		if *nickname == "" {
			parts = append(parts, "清空称谓")
		} else {
			parts = append(parts, "称谓改为「"+*nickname+"」")
		}
	}
	if profile != nil {
		if *profile == "" {
			parts = append(parts, "清空自我介绍")
		} else {
			parts = append(parts, fmt.Sprintf("自我介绍改为 %d 字", len([]rune(*profile))))
		}
	}
	return parts
}

// describeMCPToolSwitches 说明这次改内置工具开关实际动了哪些。
//
// PUT /api/mcp/tools 是整表替换：模型每次都会把仍然启用的几十个名字一起发来，
// 所以不能照抄请求体里的列表——那样只能写出「启用 64 个工具：…」，被 maxDetailRunes
// 截断后连这次关了谁都看不见（实测关掉 memory_write 时恰好在省略号后面）。
// 跟当前生效的开关做差分，只报变化的名字。
func describeMCPToolSwitches(r *http.Request) string { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return ""
	}
	var req struct {
		Enabled []string `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.Enabled == nil {
		// 缺 enabled 字段是调用方的错（服务端会 400），不是一次开关变更。
		return ""
	}
	want := make(map[string]bool, len(req.Enabled))
	for _, n := range req.Enabled {
		want[n] = true
	}
	var cur map[string]bool
	if mcpToolSwitchesLookup != nil {
		cur = mcpToolSwitchesLookup()
	}
	if cur == nil {
		// 没有当前快照（测试或启动早期）：至少说清规模。
		if len(req.Enabled) == 0 {
			return "关闭全部内置工具"
		}
		return fmt.Sprintf("内置工具开关改为启用 %d 个工具", len(req.Enabled))
	}
	var turnedOn, turnedOff []string
	for name, was := range cur {
		switch {
		case want[name] && !was:
			turnedOn = append(turnedOn, name)
		case !want[name] && was:
			turnedOff = append(turnedOff, name)
		}
	}
	sort.Strings(turnedOn)
	sort.Strings(turnedOff)
	parts := make([]string, 0, 2)
	if len(turnedOn) > 0 {
		parts = append(parts, "开启内置工具："+joinToolNames(turnedOn))
	}
	if len(turnedOff) > 0 {
		parts = append(parts, "关闭内置工具："+joinToolNames(turnedOff))
	}
	if len(parts) == 0 {
		return "内置工具开关无变化"
	}
	return strings.Join(parts, "；")
}

// joinToolNames 列工具名，超过 6 个就收成「等 N 个」，让差分本身保持可读。
func joinToolNames(names []string) string {
	const maxShown = 6
	if len(names) > maxShown {
		return strings.Join(names[:maxShown], "、") + fmt.Sprintf(" 等 %d 个", len(names))
	}
	return strings.Join(names, "、")
}

// describeProjectSkillDirs 说明项目技能目录的数量。
func describeProjectSkillDirs(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return ""
	}
	var req struct {
		Dirs []string `json:"dirs"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return ""
	}
	return fmt.Sprintf("项目技能目录：%d 个", len(req.Dirs))
}

// describeProjectSkillRepos 说明项目技能仓库的数量与地址。
func describeProjectSkillRepos(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return ""
	}
	var req struct {
		Repos []struct {
			URL string `json:"url"`
		} `json:"repos"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return ""
	}
	if len(req.Repos) == 0 {
		return "清空项目技能仓库"
	}
	urls := make([]string, 0, len(req.Repos))
	for _, repo := range req.Repos {
		if repo.URL != "" {
			urls = append(urls, repo.URL)
		}
	}
	if len(urls) == 0 {
		return "清空项目技能仓库"
	}
	return fmt.Sprintf("项目技能仓库：%d 个（%s）", len(urls), strings.Join(urls, "、"))
}

// describeSkillWrite 说清这次写的是哪个技能：只说「写入技能」，用户没法判断
// 该不该点允许。技能名是模型填的那一个；action=create 标明是新建。
func describeSkillWrite(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil || len(raw) == 0 {
		return ""
	}
	var body struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(body.Action), "create") {
		return fmt.Sprintf("新建技能「%s」", name)
	}
	return fmt.Sprintf("修改技能「%s」", name)
}

// describeMCPServers 列出 MCP 服务的增删：整段替换，没列出的会被删掉。
func describeMCPServers(servers []struct {
	Name string `json:"name"`
},
) []string {
	newNames := make([]string, 0, len(servers))
	for _, s := range servers {
		if s.Name != "" {
			newNames = append(newNames, s.Name)
		}
	}
	var oldNames []string
	if mcpServerNamesLookup != nil {
		oldNames = mcpServerNamesLookup()
	}

	added, removed := diffNames(oldNames, newNames)
	if len(added) == 0 && len(removed) == 0 {
		return []string{"MCP 服务列表无变化"}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "新增 MCP 服务："+strings.Join(added, "、"))
	}
	if len(removed) > 0 {
		parts = append(parts, "删除 MCP 服务："+strings.Join(removed, "、"))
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

// describePortMapping 生成「删的是哪条映射」那段人话。
//
// 对象在查询串里（DELETE /api/proxy/ports?port=<localPort>）。查得到映射就
// 带出名字与目标，查不到退回 localPort——查不到只是描述不够好，拦不拦是
// 另一回事（与 taskLookup 同一条规矩）。
func describePortMapping(r *http.Request) string {
	lp, err := strconv.Atoi(r.URL.Query().Get("port"))
	if err != nil || lp <= 0 {
		return ""
	}
	if portMappingLookup == nil {
		return "端口映射 #" + strconv.Itoa(lp)
	}
	p, ok := portMappingLookup(lp)
	if !ok {
		return "端口映射 #" + strconv.Itoa(lp)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = "#" + strconv.Itoa(lp)
	}
	host := p.Host
	if host == "" {
		host = "127.0.0.1"
	}
	direction := "正向"
	if p.IsReverse() {
		direction = "反向"
	}
	return "端口映射「" + name + "」（" + direction + " " + host + ":" + strconv.Itoa(p.Port) + "）"
}

// scanRiskNote 是扫描类确认卡片上固定要带的危险性提示：扫描会向目标网段
// 里的每个地址发起 TCP 探测，有些网络环境的安全策略会拦截或告警。
const scanRiskNote = "会向网段内地址发起端口探测，可能触发安全策略告警"

// describeLanScan 生成「扫的是哪个网段、由谁扫」，并带上危险性提示。
//
// 扫局域网是读内网的动作，确认卡片上必须写清楚这几件事，否则用户只能闭眼点
// 「允许」。
func describeLanScan(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return ""
	}
	var body struct {
		Where string `json:"where"`
		CIDR  string `json:"cidr"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	who := "服务端"
	if body.Where == "client" {
		who = "在线客户端"
	}
	cidr := strings.TrimSpace(body.CIDR)
	if cidr == "" {
		cidr = "它的所有网卡所在网段"
	}
	return "扫描 " + cidr + "（由" + who + "执行）；" + scanRiskNote
}

// deviceLookup 由 main 注入：按设备 ID 查显示名（查不到只是描述不够好，
// 不能挡住弹窗）。
var deviceLookup func(deviceID string) (name string, ok bool)

// SetDeviceLookup 由 main 在启动时调用，注入桥接器名字查询。
func SetDeviceLookup(fn func(deviceID string) (string, bool)) {
	deviceLookup = fn
}

func deviceNameLabel(id string) string {
	if deviceLookup != nil {
		if name, ok := deviceLookup(id); ok && name != "" {
			return name
		}
	}
	return id
}

// describeConnectionScan 生成 /api/connections/scan 的确认说明：由哪台桥接器
// 去扫、扫哪个网段（空 = 它的全部网卡），以及扫描的危险性。
func describeConnectionScan(r *http.Request) string {
	raw, err := readAndRestoreBody(r)
	if err != nil {
		return ""
	}
	var body struct {
		DeviceID string `json:"device_id"`
		CIDR     string `json:"cidr"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	who := "这台桥接器"
	if id := strings.TrimSpace(body.DeviceID); id != "" {
		who = "桥接器「" + deviceNameLabel(id) + "」"
	}
	cidr := strings.TrimSpace(body.CIDR)
	if cidr == "" {
		cidr = "它所有网卡所在网段"
	}
	return "由" + who + "扫描 " + cidr + "；" + scanRiskNote
}

// describeMemoryWrite 生成记忆写入/删除的「动的是哪一条」：写入时报主题与内容，
// 删除时报条目 id。读不到请求体时返回空串，由 Describe 退回到方法+路径。
func describeMemoryWrite(r *http.Request) string {
	if r.Method == http.MethodPost && r.URL.Path == "/api/self-improve/memory" {
		raw, err := readAndRestoreBody(r)
		if err != nil || len(raw) == 0 {
			return ""
		}
		var body struct {
			Subject string `json:"subject"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return ""
		}
		subject := strings.TrimSpace(body.Subject)
		content := strings.TrimSpace(body.Content)
		if subject == "" && content == "" {
			return ""
		}
		return fmt.Sprintf("记忆「%s」：%s", subject, content)
	}
	if r.Method == http.MethodDelete {
		// 记忆 id 是字符串（如 mem-20261217-abcd），不是纯数字，不能用 shortID。
		if id := path.Base(strings.TrimSuffix(r.URL.Path, "/")); id != "" && id != "memory" {
			if memorySubjectLookup != nil {
				if subject, ok := memorySubjectLookup(id); ok && subject != "" {
					return fmt.Sprintf("记忆「%s」（%s）", subject, id)
				}
			}
			return "记忆 " + id
		}
	}
	return ""
}
