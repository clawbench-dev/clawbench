package mcpserver

import (
	"context"
	"net/url"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 待办模块的工具：列出 / 新建 / 修改 / 删除。
//
// 只做参数转发到主进程的 /api/todos 接口，规则（校验、项目归属、确认）留在
// 服务端一处。作用域固定为当前项目（网关自动带项目 cookie）；list_todos 可
// 以用 all=true 看全部项目。
func init() {
	register(toolsTodo)
}

type todoView struct {
	ID        int64  `json:"id" jsonschema:"待办 id"`
	Title     string `json:"title" jsonschema:"标题"`
	Detail    string `json:"detail,omitempty" jsonschema:"说明（Markdown）"`
	Status    string `json:"status" jsonschema:"状态：open（未完成）/ done（已完成）"`
	DueDate   string `json:"dueDate,omitempty" jsonschema:"截止日期 YYYY-MM-DD；空表示没设"`
	Project   string `json:"project,omitempty" jsonschema:"所属项目路径（all=true 时才填）"`
	CreatedAt string `json:"createdAt,omitempty" jsonschema:"创建时间"`
	DoneAt    string `json:"doneAt,omitempty" jsonschema:"完成时间"`
}

type rawTodo struct {
	ID          int64  `json:"id"`
	ProjectPath string `json:"projectPath"`
	Title       string `json:"title"`
	Detail      string `json:"detail"`
	Status      string `json:"status"`
	DueDate     string `json:"dueDate"`
	CreatedAt   string `json:"createdAt"`
	DoneAt      string `json:"doneAt"`
}

func toTodoView(t rawTodo, withProject bool) todoView {
	v := todoView{
		ID: t.ID, Title: t.Title, Detail: t.Detail, Status: t.Status,
		DueDate: t.DueDate, CreatedAt: t.CreatedAt, DoneAt: t.DoneAt,
	}
	if withProject {
		v.Project = t.ProjectPath
	}
	return v
}

func todoIDPath(id int64) string {
	return "/api/todos/" + strconv.FormatInt(id, 10)
}

// ---------- list_todos ----------

type listTodosArgs struct {
	Status string `json:"status,omitempty" jsonschema:"筛选状态：open / done / all；缺省 all"`
	Query  string `json:"query,omitempty" jsonschema:"搜索词，匹配标题或说明（不区分大小写）；传了就不按状态筛"`
	All    bool   `json:"all,omitempty" jsonschema:"true 时列出所有项目的待办（缺省只看当前项目）"`
}

type listTodosResult struct {
	Todos     []todoView `json:"todos" jsonschema:"待办列表，新的在前"`
	OpenCount int        `json:"open_count" jsonschema:"未完成条数"`
}

func registerListTodos(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_todos",
		Description: "列出待办（当前项目；all=true 看全部项目）。可按状态筛（open / done / all），" +
			"或用 query 按标题/说明搜索。待办是「以后要处理的事」：内容多、要分步、要留档的用它记，" +
			"别塞进记忆（记忆只有一句话）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args listTodosArgs) (*mcp.CallToolResult, any, error) {
		q := url.Values{}
		if args.Status != "" {
			q.Set("status", args.Status)
		}
		if args.Query != "" {
			q.Set("q", args.Query)
		}
		// GET 的项目范围是显式 query 参数（缺省 = 全部项目），不靠 cookie；
		// 所以默认把网关的当前项目带上，all=true 才留空看全部。
		if !args.All {
			if p := gw.Project(); p != "" {
				q.Set("project", p)
			}
		}
		path := "/api/todos"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		var resp struct {
			Items     []rawTodo `json:"items"`
			OpenCount int       `json:"openCount"`
		}
		if err := gw.Get(ctx, path, &resp); err != nil {
			return nil, nil, err
		}
		out := listTodosResult{Todos: make([]todoView, 0, len(resp.Items)), OpenCount: resp.OpenCount}
		for _, t := range resp.Items {
			out.Todos = append(out.Todos, toTodoView(t, args.All))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- add_todo ----------

type addTodoArgs struct {
	Title     string `json:"title" jsonschema:"要做的事（必填，一句话说清）"`
	Detail    string `json:"detail,omitempty" jsonschema:"补充说明（可选，可写 Markdown）"`
	DueDate   string `json:"due_date,omitempty" jsonschema:"截止日期 YYYY-MM-DD（可选）"`
	MessageID int64  `json:"message_id,omitempty" jsonschema:"这条待办是从哪条消息记下来的（可选）"`
}

type todoWriteResult struct {
	OK   bool     `json:"ok" jsonschema:"是否成功"`
	Todo todoView `json:"todo,omitempty" jsonschema:"写入后的待办"`
}

func registerAddTodo(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "add_todo",
		Description: "新建一条待办（记在当前项目下）。内容多、要分步、以后才处理的用它记，" +
			"不要压进记忆。due_date 只到日（YYYY-MM-DD），到期会有通知提醒。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args addTodoArgs) (*mcp.CallToolResult, any, error) {
		body := map[string]any{"title": args.Title}
		if args.Detail != "" {
			body["detail"] = args.Detail
		}
		if args.DueDate != "" {
			body["dueDate"] = args.DueDate
		}
		// 来源：内置专家调用时当前对话 id 在 context 里（见 callerctx.go），
		// 记下来，面板上才有「来源：会话」的入口（照 memory_write 的做法）。
		if caller := callerFromContext(ctx); caller.sessionID != "" {
			body["sourceSessionId"] = caller.sessionID
			if caller.agentID != "" {
				body["sourceAgentId"] = caller.agentID
			}
		}
		if args.MessageID > 0 {
			body["sourceMessageId"] = args.MessageID
		}
		var resp struct {
			OK   bool    `json:"ok"`
			Todo rawTodo `json:"todo"`
		}
		if err := gw.Post(ctx, "/api/todos", body, &resp); err != nil {
			return nil, nil, err
		}
		res, err := textResult(todoWriteResult{OK: true, Todo: toTodoView(resp.Todo, false)})
		return res, nil, err
	})
}

// ---------- update_todo ----------

type updateTodoArgs struct {
	ID      int64   `json:"id" jsonschema:"待办 id"`
	Title   *string `json:"title,omitempty" jsonschema:"新标题；不传不改"`
	Detail  *string `json:"detail,omitempty" jsonschema:"新说明；传空串清空"`
	Status  *string `json:"status,omitempty" jsonschema:"新状态：open（未完成）/ done（已完成）"`
	DueDate *string `json:"due_date,omitempty" jsonschema:"新截止日期 YYYY-MM-DD；传空串清掉截止日期"`
}

func registerUpdateTodo(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "update_todo",
		Description: "修改一条待办（只传要改的字段）。标记完成用 status=done；恢复未完成用 status=open。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateTodoArgs) (*mcp.CallToolResult, any, error) {
		body := map[string]any{}
		putPtr(body, "title", args.Title)
		putPtr(body, "detail", args.Detail)
		putPtr(body, "status", args.Status)
		putPtr(body, "dueDate", args.DueDate)
		var resp struct {
			OK   bool    `json:"ok"`
			Todo rawTodo `json:"todo"`
		}
		if err := gw.Patch(ctx, todoIDPath(args.ID), body, &resp); err != nil {
			return nil, nil, err
		}
		res, err := textResult(todoWriteResult{OK: true, Todo: toTodoView(resp.Todo, false)})
		return res, nil, err
	})
}

// ---------- delete_todo ----------

type deleteTodoArgs struct {
	ID int64 `json:"id" jsonschema:"待办 id"`
}

type deleteTodoResult struct {
	OK bool `json:"ok" jsonschema:"是否删除成功"`
}

func registerDeleteTodo(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "delete_todo",
		Description: "删除一条待办，不可恢复。只是暂时不做请用 update_todo。" +
			"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteTodoArgs) (*mcp.CallToolResult, any, error) {
		var resp struct {
			OK bool `json:"ok"`
		}
		if err := gw.Delete(ctx, todoIDPath(args.ID), &resp); err != nil {
			return nil, nil, err
		}
		res, err := textResult(deleteTodoResult{OK: true})
		return res, nil, err
	})
}

func toolsTodo(srv *mcp.Server, gw *Gateway) {
	registerListTodos(srv, gw)
	registerAddTodo(srv, gw)
	registerUpdateTodo(srv, gw)
	registerDeleteTodo(srv, gw)
}
