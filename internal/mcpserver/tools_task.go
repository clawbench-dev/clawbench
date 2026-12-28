//nolint:goconst // JSON response field names are domain strings, not config constants
package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"clawbench/internal/cardkit"
	"clawbench/internal/textutil"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// taskCardTag 是"建好的任务在回复里长成一张卡"用的内置卡片 tag。
//
// 规格由平台给（internal/cardkit 的内置表），不在任何应用清单里；这里只
// 认这个 tag，不重复声明属性。
const taskCardTag = "scheduled-task"

// taskCardBlock 生成一条任务的卡片块：一个 cb-card 围栏，内容是 cardkit
// 认得的那个 JSON 对象。JSON 用 json.Marshal 拼，id 不靠字符串拼接，避免
// 转义写错。
func taskCardBlock(id int64) string {
	raw, _ := json.Marshal(map[string]any{
		"card": taskCardTag,
		"data": map[string]any{"id": id},
	})
	return "```" + cardkit.FenceLanguage + "\n" + string(raw) + "\n```"
}

// builtinTaskCardSpec 取平台注册表里那条内置规格。规格由 cardkit 自己登记
// （App 是内置哨兵值），这里只是查，不重复声明属性。
func builtinTaskCardSpec() cardkit.Spec {
	spec, ok := cardkit.Get(taskCardTag)
	if !ok {
		// 查不到只可能是内置表丢了这条卡。写死一份最小形状，好过给模型一个
		// 空 tag 的示例。边界与内置表那条一致：任务 id 是正数（min: 1）。
		minID := 1
		return cardkit.Spec{
			Tag:        taskCardTag,
			Attributes: []cardkit.Attr{{Name: "id", Required: true, Type: cardkit.AttrNumber, Min: &minID}},
		}
	}
	return spec
}

// 定时任务与 Forge 绑定的工具模块。
//
// 字段语义以 internal/handler/clawbench_command.go 的 taskInjectTemplate 为准：
// 事件任务只在项目绑定仓库时才会触发、门控脚本（script）非 0 退出就跳过本次、
// cron 是 5 段式且按服务器本地时区解释。这些约束都必须写进工具描述里，
// 否则模型会在 400 之后才发现用法不对。
func init() {
	register(toolsTask)
}

// ---------- 主进程响应的所需字段（只抽用得到的，不照搬整个结构体）----------

// taskSummary 是列表与详情共用的精简任务视图。
type taskSummary struct {
	ID            int64  `json:"id" jsonschema:"任务 id"`
	Name          string `json:"name" jsonschema:"任务名"`
	TriggerMode   string `json:"trigger_mode" jsonschema:"触发方式：cron / event / email / webhook"`
	WebhookToken  string `json:"webhook_token,omitempty" jsonschema:"Webhook 令牌（仅 webhook 任务）；地址是 /api/webhook/tasks/{token}"`
	Cron          string `json:"cron,omitempty" jsonschema:"5 段式 cron 表达式（仅 cron 任务）"`
	EventTypes    string `json:"event_types,omitempty" jsonschema:"订阅的仓库事件（仅 event 任务）"`
	AgentID       string `json:"agent_id,omitempty" jsonschema:"执行任务的专家 id"`
	Prompt        string `json:"prompt,omitempty" jsonschema:"传给 AI 的提示词"`
	Enabled       bool   `json:"enabled" jsonschema:"是否可运行（只有在 status 为 active 时才为 true）"`
	Status        string `json:"status" jsonschema:"任务状态：active / paused / completed"`
	RepeatMode    string `json:"repeat_mode,omitempty" jsonschema:"重复模式：once / limited / unlimited"`
	MaxRuns       int    `json:"max_runs,omitempty" jsonschema:"最大执行次数（limited 时有效）"`
	RunCount      int    `json:"run_count" jsonschema:"已执行次数"`
	NextRunAt     string `json:"next_run_at,omitempty" jsonschema:"下次计划运行时间（cron 任务）"`
	LastRunAt     string `json:"last_run_at,omitempty" jsonschema:"最近一次运行时间"`
	Script        string `json:"script,omitempty" jsonschema:"门控脚本（退出码 0 才调用 AI）"`
	ScriptTimeout int    `json:"script_timeout,omitempty" jsonschema:"门控脚本超时秒数，0 表示服务端默认 300"`
}

// rawTask 对应主进程 ScheduledTask 的 JSON 形状（时间字段是 RFC3339 字符串）。
type rawTask struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	CronExpr      string `json:"cronExpr"`
	TriggerMode   string `json:"triggerMode"`
	WebhookToken  string `json:"webhookToken"`
	EventTypes    string `json:"eventTypes"`
	AgentID       string `json:"agentId"`
	Prompt        string `json:"prompt"`
	Status        string `json:"status"`
	RepeatMode    string `json:"repeatMode"`
	MaxRuns       int    `json:"maxRuns"`
	RunCount      int    `json:"runCount"`
	NextRunAt     string `json:"nextRunAt"`
	LastRunAt     string `json:"lastRunAt"`
	Script        string `json:"script"`
	ScriptTimeout int    `json:"scriptTimeout"`
}

func toTaskSummary(t rawTask) taskSummary {
	mode := t.TriggerMode
	if mode == "" {
		mode = "cron"
	}
	return taskSummary{
		ID:            t.ID,
		Name:          t.Name,
		TriggerMode:   mode,
		WebhookToken:  t.WebhookToken,
		Cron:          t.CronExpr,
		EventTypes:    t.EventTypes,
		AgentID:       t.AgentID,
		Prompt:        t.Prompt,
		Enabled:       t.Status == "active",
		Status:        t.Status,
		RepeatMode:    t.RepeatMode,
		MaxRuns:       t.MaxRuns,
		RunCount:      t.RunCount,
		NextRunAt:     t.NextRunAt,
		LastRunAt:     t.LastRunAt,
		Script:        t.Script,
		ScriptTimeout: t.ScriptTimeout,
	}
}

// rawExecution 对应主进程 Execution 的 JSON 形状。
type rawExecution struct {
	ID           int64   `json:"id"`
	Status       string  `json:"status"`
	TriggerType  string  `json:"triggerType"`
	CreatedAt    string  `json:"createdAt"`
	SessionID    string  `json:"sessionId"`
	Content      *string `json:"content"`
	EventURL     string  `json:"eventUrl"`
	EventSummary string  `json:"eventSummary"`
	Script       *struct {
		ExitCode int    `json:"exitCode"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	} `json:"script"`
}

// executionSummary 是给模型的执行记录精简视图。
// 正文可能很长，列表里只给开头，需要完整内容时让模型去会话里看。
type executionSummary struct {
	ID           int64  `json:"id" jsonschema:"执行记录 id"`
	Status       string `json:"status" jsonschema:"运行状态：running / success / failed / cancelled / skipped"`
	TriggerType  string `json:"trigger_type" jsonschema:"触发来源：auto / manual / webhook"`
	CreatedAt    string `json:"created_at" jsonschema:"开始时间"`
	SessionID    string `json:"session_id,omitempty" jsonschema:"这次执行对应的会话 id"`
	EventSummary string `json:"event_summary,omitempty" jsonschema:"触发它的仓库事件"`
	EventURL     string `json:"event_url,omitempty" jsonschema:"触发它的仓库事件链接"`
	Excerpt      string `json:"excerpt,omitempty" jsonschema:"回复正文的开头（可能被截断）"`
	ScriptExit   *int   `json:"script_exit,omitempty" jsonschema:"门控脚本退出码（任务配置了脚本时才有）"`
	ScriptStderr string `json:"script_stderr,omitempty" jsonschema:"门控脚本错误输出"`
}

// maxExcerptRunes 控制执行记录里正文摘要的长度，避免一次返回几万字。
const maxExcerptRunes = 200

func toExecutionSummary(e rawExecution) executionSummary {
	out := executionSummary{
		ID:           e.ID,
		Status:       e.Status,
		TriggerType:  e.TriggerType,
		CreatedAt:    e.CreatedAt,
		SessionID:    e.SessionID,
		EventSummary: e.EventSummary,
		EventURL:     e.EventURL,
	}
	if e.Content != nil {
		out.Excerpt = textutil.TruncateRunes(*e.Content, maxExcerptRunes, "…")
	}
	if e.Script != nil {
		exit := e.Script.ExitCode
		out.ScriptExit = &exit
		out.ScriptStderr = textutil.TruncateRunes(e.Script.Stderr, maxExcerptRunes, "…")
	}
	return out
}

// taskIDPath 拼接 /api/tasks/{id}，防止调用方传入非法 id 时拼出奇怪的路径。
func taskIDPath(id int64) string {
	return "/api/tasks/" + strconv.FormatInt(id, 10)
}

// ---------- list_tasks ----------

type listTasksArgs struct{}

type listTasksResult struct {
	Tasks     []taskSummary `json:"tasks" jsonschema:"当前项目的定时任务"`
	HasUnread bool          `json:"has_unread" jsonschema:"是否有未读的执行结果"`
}

func toolsTask(srv *mcp.Server, gw *Gateway) {
	registerListTasks(srv, gw)
	registerGetTask(srv, gw)
	registerCreateTask(srv, gw)
	registerUpdateTask(srv, gw)
	registerDeleteTask(srv, gw)
	registerListTaskExecutions(srv, gw)
	registerGetForgeBinding(srv, gw)
}

func registerListTasks(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "list_tasks",
		Description: "列出当前项目的定时任务（cron / event / email / webhook），返回精简字段。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ listTasksArgs) (*mcp.CallToolResult, any, error) {
		var resp struct {
			Tasks     []rawTask `json:"tasks"`
			HasUnread bool      `json:"hasUnread"`
		}
		if err := gw.Get(ctx, "/api/tasks", &resp); err != nil {
			return nil, nil, err
		}
		out := listTasksResult{Tasks: make([]taskSummary, 0, len(resp.Tasks)), HasUnread: resp.HasUnread}
		for _, t := range resp.Tasks {
			out.Tasks = append(out.Tasks, toTaskSummary(t))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- get_task ----------

type getTaskArgs struct {
	ID int64 `json:"id" jsonschema:"任务 id"`
}

func registerGetTask(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "get_task",
		Description: "查看一个定时任务的完整配置与运行计数。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getTaskArgs) (*mcp.CallToolResult, any, error) {
		var t rawTask
		if err := gw.Get(ctx, taskIDPath(args.ID), &t); err != nil {
			return nil, nil, err
		}
		res, err := textResult(toTaskSummary(t))
		return res, nil, err
	})
}

// ---------- create_task ----------

type createTaskArgs struct {
	Name              string `json:"name" jsonschema:"任务名（必填）"`
	AgentID           string `json:"agent_id" jsonschema:"执行任务的专家 id（必填，从 list_agents 取）"`
	Prompt            string `json:"prompt" jsonschema:"每次执行传给 AI 的提示词（必填）"`
	TriggerMode       string `json:"trigger_mode,omitempty" jsonschema:"触发方式：cron（默认）/ event / email / webhook"`
	CronExpr          string `json:"cron_expr,omitempty" jsonschema:"5 段式 cron 表达式，服务器本地时区；cron 任务必填，非法时返回 400"`
	EventTypes        string `json:"event_types,omitempty" jsonschema:"逗号分隔的仓库事件，event 任务必填：issue.opened/closed/reopened/commented、pr.opened/closed/merged/reopened/commented、pipeline_done"`
	MailAccountID     int64  `json:"mail_account_id,omitempty" jsonschema:"监听的邮箱账号 id，只在邮件任务（触发方式为 email）时必填"`
	MailFolder        string `json:"mail_folder,omitempty" jsonschema:"监听的文件夹（IMAP 路径），留空为收件箱"`
	MailFrom          string `json:"mail_from,omitempty" jsonschema:"发件人门控（子串、不区分大小写）"`
	MailSubject       string `json:"mail_subject,omitempty" jsonschema:"主题门控（子串、不区分大小写）"`
	MailBody          string `json:"mail_body,omitempty" jsonschema:"正文门控（子串、不区分大小写）"`
	MailHasAttachment bool   `json:"mail_has_attachment,omitempty" jsonschema:"是否要求邮件带附件"`
	RepeatMode        string `json:"repeat_mode,omitempty" jsonschema:"重复模式：once / limited / unlimited（默认 unlimited）；event 任务忽略"`
	MaxRuns           int    `json:"max_runs,omitempty" jsonschema:"最大执行次数，limited 模式必填且大于 0；event 任务忽略"`
	Script            string `json:"script,omitempty" jsonschema:"可选门控脚本，调用 AI 前在项目目录执行；退出码 0 才调用 AI，否则跳过本次。提示词可用 {{code}} {{stdout}} {{stderr}} {{output}}"`
	ScriptTimeout     int    `json:"script_timeout,omitempty" jsonschema:"门控脚本超时秒数；0 表示服务端默认 300，负数非法"`
}

type createTaskResult struct {
	Task taskSummary `json:"task" jsonschema:"新建的任务"`
	// RequiredReplyTag 是"必须在回复里原样输出"的卡片块（cb-card 围栏 + JSON），
	// 前端靠它渲染任务卡片。
	RequiredReplyTag string `json:"required_reply_tag" jsonschema:"必须在回复中原样输出这段 cb-card 围栏代码块，前端靠它渲染任务卡片"`
}

func registerCreateTask(srv *mcp.Server, gw *Gateway) {
	// 描述的示例用 cardkit.FormatExample 生成：规范形状只有一处写，改格式不用
	// 回来改这段提示词。
	example := cardkit.FormatExample(builtinTaskCardSpec())
	addTool(srv, &mcp.Tool{
		Name: "create_task",
		Description: "新建一个定时任务（cron / event / email / webhook）。\n" +
			"- event：创建前必须先调用 get_forge_binding；未绑定仓库的事件任务永远不会触发，此时让用户先绑定而不是创建一个不跑的任务。事件任务忽略 repeat_mode / max_runs。\n" +
			"- cron：不要建 `* * * * *` 这类极高频任务，除非用户确认。\n" +
			"- email：只对配置之后新到的邮件生效。\n" +
			"- webhook：创建后服务端会生成一个 Webhook 地址（响应里的 webhookToken），外部往它 POST 就触发。\n" +
			"创建成功后必须在回复中原样输出一个 `" + cardkit.FenceLanguage + "` 围栏代码块（把示例里的 id 换成实际的任务 id），前端靠它渲染任务卡片，形状如下：\n" + example,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args createTaskArgs) (*mcp.CallToolResult, any, error) {
		body := map[string]any{
			"name":     args.Name,
			"agent_id": args.AgentID,
			"prompt":   args.Prompt,
		}
		putIfNonEmpty(body, "cron_expr", args.CronExpr)
		putIfNonEmpty(body, "trigger_mode", args.TriggerMode)
		putIfNonEmpty(body, "event_types", args.EventTypes)
		putIfNonEmpty(body, "mail_folder", args.MailFolder)
		putIfNonEmpty(body, "mail_from", args.MailFrom)
		putIfNonEmpty(body, "mail_subject", args.MailSubject)
		putIfNonEmpty(body, "mail_body", args.MailBody)
		putIfNonEmpty(body, "repeat_mode", args.RepeatMode)
		putIfNonEmpty(body, "script", args.Script)
		if args.MailAccountID > 0 {
			body["mail_account_id"] = args.MailAccountID
		}
		if args.MailHasAttachment {
			body["mail_has_attachment"] = true
		}
		if args.MaxRuns > 0 {
			body["max_runs"] = args.MaxRuns
		}
		if args.ScriptTimeout > 0 {
			body["script_timeout"] = args.ScriptTimeout
		}

		var resp struct {
			OK   bool    `json:"ok"`
			Task rawTask `json:"task"`
		}
		if err := gw.Post(ctx, "/api/tasks", body, &resp); err != nil {
			return nil, nil, err
		}
		res, err := textResult(createTaskResult{
			Task:             toTaskSummary(resp.Task),
			RequiredReplyTag: taskCardBlock(resp.Task.ID),
		})
		return res, nil, err
	})
}

// ---------- update_task ----------

// updateTaskArgs 全是指针：nil 表示不修改，避免把可选字段覆盖成零值。
//
// 注意空串语义：除 script 与 target 类字段外，后端对这些字符串字段的判断是
// `req.X != ""` 才写（internal/plugin/tasks/scheduler.go），所以空串等于「不修改」。
// 只有 script 用指针判断「是否提供」，空串才是真正的清除。
type updateTaskArgs struct {
	ID            int64   `json:"id" jsonschema:"任务 id"`
	Name          *string `json:"name,omitempty" jsonschema:"新任务名；空串视为不修改"`
	AgentID       *string `json:"agent_id,omitempty" jsonschema:"新的执行专家 id；空串视为不修改"`
	Prompt        *string `json:"prompt,omitempty" jsonschema:"新的提示词；空串视为不修改"`
	CronExpr      *string `json:"cron_expr,omitempty" jsonschema:"新的 5 段式 cron 表达式；空串视为不修改"`
	TriggerMode   *string `json:"trigger_mode,omitempty" jsonschema:"新的触发方式：cron / event / email / webhook；空串视为不修改"`
	EventTypes    *string `json:"event_types,omitempty" jsonschema:"新的逗号分隔仓库事件；空串视为不修改（不能借此取消全部订阅）"`
	RepeatMode    *string `json:"repeat_mode,omitempty" jsonschema:"新的重复模式：once / limited / unlimited；空串视为不修改"`
	MaxRuns       *int    `json:"max_runs,omitempty" jsonschema:"新的最大执行次数；不传视为不修改"`
	Script        *string `json:"script,omitempty" jsonschema:"新的门控脚本；空串表示清除脚本，这是唯一支持清空的字段"`
	ScriptTimeout *int    `json:"script_timeout,omitempty" jsonschema:"新的脚本超时秒数；0 表示服务端默认 300，不传视为不修改"`
}

func registerUpdateTask(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "update_task",
		Description: "修改定时任务配置（部分更新，只传要改的字段）。改已完成的（completed）任务会重新激活它。" +
			"不含暂停/恢复/手动触发。" +
			"空串语义：name / agent_id / prompt / cron_expr / trigger_mode / event_types / repeat_mode 传空串与不传等价，" +
			"都表示「不修改」，不能用来清空或取消事件订阅；只有 script 支持传空串清除。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateTaskArgs) (*mcp.CallToolResult, any, error) {
		body := map[string]any{"action": "update"}
		putPtr(body, "name", args.Name)
		putPtr(body, "agent_id", args.AgentID)
		putPtr(body, "prompt", args.Prompt)
		putPtr(body, "cron_expr", args.CronExpr)
		putPtr(body, "trigger_mode", args.TriggerMode)
		putPtr(body, "event_types", args.EventTypes)
		putPtr(body, "repeat_mode", args.RepeatMode)
		putPtr(body, "max_runs", args.MaxRuns)
		putPtr(body, "script", args.Script)
		putPtr(body, "script_timeout", args.ScriptTimeout)

		var resp struct {
			OK   bool    `json:"ok"`
			Task rawTask `json:"task"`
		}
		// 改任务是 PUT /api/tasks/{id} + body.action=update（没有 PATCH 分支）。
		if err := gw.do(ctx, http.MethodPut, taskIDPath(args.ID), body, &resp); err != nil {
			return nil, nil, err
		}
		res, err := textResult(toTaskSummary(resp.Task))
		return res, nil, err
	})
}

// ---------- delete_task ----------

type deleteTaskArgs struct {
	ID int64 `json:"id" jsonschema:"任务 id"`
}

type deleteTaskResult struct {
	OK bool `json:"ok" jsonschema:"是否删除成功"`
}

func registerDeleteTask(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "delete_task",
		Description: "删除一个定时任务及其全部执行记录（运行中会先中止），不可恢复。" +
			"只是暂时停用请用 update_task。" +
			"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteTaskArgs) (*mcp.CallToolResult, any, error) {
		var resp struct {
			OK bool `json:"ok"`
		}
		if err := gw.Delete(ctx, taskIDPath(args.ID), &resp); err != nil {
			return nil, nil, err
		}
		res, err := textResult(deleteTaskResult{OK: true})
		return res, nil, err
	})
}

// ---------- list_task_executions ----------

type listTaskExecutionsArgs struct {
	ID    int64 `json:"id" jsonschema:"任务 id"`
	Limit int   `json:"limit,omitempty" jsonschema:"最多返回多少条（按时间倒序）；缺省 20，上限 100"`
}

// 执行记录分页边界：默认 20 条、最多 100 条。
const (
	defaultExecutionLimit = 20
	maxExecutionLimit     = 100
)

type listTaskExecutionsResult struct {
	Executions []executionSummary `json:"executions" jsonschema:"执行记录，按时间倒序"`
	HasMore    bool               `json:"has_more,omitempty" jsonschema:"是否还有更早的记录；为 true 时可再次调用来查看更早部分（当前工具暂不支持游标，仅作提示）"`
}

func registerListTaskExecutions(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_task_executions",
		Description: "查看一个定时任务的执行记录（倒序）：状态、触发来源、时间、会话 id、仓库事件、脚本退出码；正文只给开头摘要。" +
			"默认返回最近 20 条，最多 100 条；has_more 为 true 说明还有更早的记录。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args listTaskExecutionsArgs) (*mcp.CallToolResult, any, error) {
		// 缺省不能拉全量：长期任务攒上千条会把模型上下文一次吃满。
		limit := args.Limit
		if limit <= 0 {
			limit = defaultExecutionLimit
		}
		if limit > maxExecutionLimit {
			limit = maxExecutionLimit
		}
		path := taskIDPath(args.ID) + "/executions?limit=" + strconv.Itoa(limit)
		var resp struct {
			Executions []rawExecution `json:"executions"`
			HasMore    bool           `json:"hasMore"`
		}
		if err := gw.Get(ctx, path, &resp); err != nil {
			return nil, nil, err
		}
		out := listTaskExecutionsResult{
			Executions: make([]executionSummary, 0, len(resp.Executions)),
			HasMore:    resp.HasMore,
		}
		for _, e := range resp.Executions {
			out.Executions = append(out.Executions, toExecutionSummary(e))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- get_forge_binding ----------

type getForgeBindingArgs struct{}

type forgeBinding struct {
	Platform  string `json:"platform" jsonschema:"代码平台，如 github / gitlab"`
	Host      string `json:"host" jsonschema:"仓库主机"`
	Scheme    string `json:"scheme,omitempty" jsonschema:"访问协议：http / https"`
	Owner     string `json:"owner" jsonschema:"仓库所属用户或组织"`
	Repo      string `json:"repo" jsonschema:"仓库名"`
	Slug      string `json:"slug,omitempty" jsonschema:"owner/repo 形式"`
	SyncError string `json:"sync_error,omitempty" jsonschema:"轮询仓库失败时的错误说明（有值说明事件可能收不到）"`
}

type getForgeBindingResult struct {
	Bound bool `json:"bound" jsonschema:"项目是否已绑定仓库；false 时事件任务永远不会触发"`
	// Binding 用指针：未绑定时要显式为 null，而不是一个空对象。
	Binding *forgeBinding `json:"binding" jsonschema:"绑定的仓库；未绑定时为 null"`
	// Suggested 是主进程根据 git remote 推测的候选仓库，仅供用户确认后绑定。
	Suggestions []string `json:"suggested,omitempty" jsonschema:"候选仓库（需用户确认后再绑定，本工具不负责绑定）"`
}

func registerGetForgeBinding(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "get_forge_binding",
		Description: "查询当前项目绑定的代码仓库（创建 event 任务前必须先查；binding 为 null 时提示用户先绑定）。" +
			"注意：查询可能顺带把项目自动绑定到 git remote 指向的官方平台仓库。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ getForgeBindingArgs) (*mcp.CallToolResult, any, error) {
		var resp struct {
			Binding *struct {
				Platform  string `json:"platform"`
				Host      string `json:"host"`
				Scheme    string `json:"scheme"`
				Owner     string `json:"owner"`
				Repo      string `json:"repo"`
				Slug      string `json:"slug"`
				SyncError *struct {
					Error string `json:"error"`
				} `json:"syncError"`
			} `json:"binding"`
			Suggested map[string]any `json:"suggested"`
		}
		if err := gw.Get(ctx, "/api/forge/binding", &resp); err != nil {
			return nil, nil, err
		}
		out := getForgeBindingResult{}
		if b := resp.Binding; b != nil {
			out.Bound = true
			fb := &forgeBinding{
				Platform: b.Platform,
				Host:     b.Host,
				Scheme:   b.Scheme,
				Owner:    b.Owner,
				Repo:     b.Repo,
				Slug:     b.Slug,
			}
			if b.SyncError != nil {
				fb.SyncError = b.SyncError.Error
			}
			out.Binding = fb
		}
		if resp.Suggested != nil {
			out.Suggestions = describeSuggestedBinding(resp.Suggested)
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// describeSuggestedBinding 把主进程给的候选仓库渲染成 owner/repo 字符串。
func describeSuggestedBinding(s map[string]any) []string {
	str := func(k string) string {
		if v, ok := s[k].(string); ok {
			return v
		}
		return ""
	}
	owner, repo := str("owner"), str("repo")
	if owner == "" || repo == "" {
		return nil
	}
	return []string{owner + "/" + repo}
}

// ---------- 小工具 ----------

// putIfNonEmpty 只把非空字符串写进请求体：主进程对空串的语义是「必填缺失」，
// 提交空字段等于把可选项也当成非法输入。
func putIfNonEmpty(body map[string]any, key, val string) {
	if val != "" {
		body[key] = val
	}
}

// putPtr 在指针非 nil 时写入：部分更新靠「键缺失」表达「保持不变」。
func putPtr[T any](body map[string]any, key string, val *T) {
	if val != nil {
		body[key] = *val
	}
}
