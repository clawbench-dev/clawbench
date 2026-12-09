package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clawbench/internal/cardkit"
)

// 待办工具模块：对接内置的托管应用 todo-app。
//
// 与内部/handler/clawbench_command.go 的 todoInjectTemplate 同一套接口，
// 但区别在于待办走的是**应用代理**（/api/apps/todo-app/...），不是普通平台 API，
// 因此有两个应用特有状态必须在这里处理，不能让模型自己猜：
//   - 409：应用没在运行，先 POST /api/apps/todo-app/start 再重试**一次**；
//   - 404：应用没安装，返回一句人能读懂的中文错误，而不是裸的 404。
//
// 卡片提示取自应用清单里声明的作用域 command:cb-todo，创建成功后随结果带回，
// 模型照它输出标签，前端才能把待办渲染成卡片。
func init() {
	register(toolsTodo)
}

const (
	// todoAppID 是内置待办应用的托管 id。
	todoAppID = "todo-app"
	// todoBasePath 是经应用代理访问待办后端的路径前缀。
	todoBasePath = "/api/apps/" + todoAppID
	// todoCardScope 是待办卡片在清单里声明的作用域。
	todoCardScope = "command:cb-todo"
)

// todoItem 是给模型的待办精简视图：只给 id、标题、是否完成。
type todoItem struct {
	ID    int64  `json:"id" jsonschema:"待办 id"`
	Title string `json:"title" jsonschema:"待办标题"`
	Done  bool   `json:"done" jsonschema:"是否已完成"`
}

// rawTodo 对应待办后端返回的 JSON 形状（时间等字段用不到，不抽）。
type rawTodo struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

func toTodoItem(t rawTodo) todoItem {
	return todoItem{ID: t.ID, Title: t.Title, Done: t.Done}
}

// todoIDPath 拼接待办单项路径，防止非法 id 拼出奇怪的路径。
func todoIDPath(id int64) string {
	return todoBasePath + "/api/todos/" + strconv.FormatInt(id, 10)
}

// isAppNotInstalled 判断 404 是否真的是「应用没安装」。
//
// 应用代理在应用未注册时回 {"error":"app not found"}；而待办后端自己也会
// 在找不到条目时回 404（例如 get_todo 的 id 不存在），错误文本是别的。
// 两者必须分开：前者让用户去装应用，后者只是 id 错了。
func isAppNotInstalled(err error) bool {
	var ge *GatewayError
	if !errors.As(err, &ge) || ge.Status != http.StatusNotFound {
		return false
	}
	return ge.Message == "app not found"
}

// withTodoApp 执行一个待办请求；遇到 409（应用未启动）先拉起应用再重试一次。
//
// 只重试一次是刻意的：拉起之后仍是 409，说明应用真的起不来（命令缺失、
// 端口起不来或启动超时），继续重试只会把一次明确的失败拖成几十秒的等待。
func withTodoApp(ctx context.Context, gw *Gateway, call func() error) error {
	err := call()
	var ge *GatewayError
	if !errors.As(err, &ge) || ge.Status != http.StatusConflict {
		return err
	}
	// 启动接口成功只代表「已受理启动」，应用真正监听端口还需要一点时间；
	// 紧接着的那一次重试跟着应用自己的就绪检查走，这里不再额外等待。
	if startErr := gw.Post(ctx, todoBasePath+"/start", nil, nil); startErr != nil {
		return fmt.Errorf("待办应用没有运行，尝试启动也失败了：%w", startErr)
	}
	if retryErr := call(); retryErr != nil {
		return fmt.Errorf("待办应用启动后仍无法访问：%w", retryErr)
	}
	return nil
}

// todoFriendlyErr 把应用相关的 404 换成模型能直接转述给用户的话。
func todoFriendlyErr(err error) error {
	if isAppNotInstalled(err) {
		return errors.New("待办应用未安装：请在应用中心安装「待办」后再试")
	}
	return err
}

func toolsTodo(srv *mcp.Server, gw *Gateway) {
	registerListTodos(srv, gw)
	registerCreateTodo(srv, gw)
	registerGetTodo(srv, gw)
	registerToggleTodo(srv, gw)
	registerDeleteTodo(srv, gw)
}

// ---------- list_todos ----------

type listTodosArgs struct {
	// 目前后端不支持过滤，保留空结构体是为了让模型知道该工具没有参数。
}

type listTodosResult struct {
	Todos []todoItem `json:"todos" jsonschema:"全部待办，按创建时间倒序"`
}

func registerListTodos(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "list_todos",
		Description: "列出待办应用里的全部待办（按创建时间倒序），返回 id、标题、是否完成。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ listTodosArgs) (*mcp.CallToolResult, any, error) {
		var resp struct {
			Todos []rawTodo `json:"todos"`
		}
		err := withTodoApp(ctx, gw, func() error {
			return gw.Get(ctx, todoBasePath+"/api/todos", &resp)
		})
		if err != nil {
			return nil, nil, todoFriendlyErr(err)
		}
		out := listTodosResult{Todos: make([]todoItem, 0, len(resp.Todos))}
		for _, t := range resp.Todos {
			out.Todos = append(out.Todos, toTodoItem(t))
		}
		res, err := textResult(out)
		return res, nil, err
	})
}

// ---------- create_todo ----------

type createTodoArgs struct {
	Title string `json:"title" jsonschema:"待办标题（必填，最多 200 字，用用户的语言）"`
}

type createTodoResult struct {
	Todo todoItem `json:"todo" jsonschema:"新建的待办"`
	// CardPrompt 是应用清单里为 cb-todo 作用域声明的卡片提示，
	// 取不到（应用未带卡片声明）时为空串、JSON 里省略。
	CardPrompt string `json:"card_prompt,omitempty" jsonschema:"提醒：按这段提示在回复里输出卡片标签，用户才能看到待办卡片"`
}

func registerCreateTodo(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "create_todo",
		Description: "新建一条待办。若返回值带 card_prompt，必须照它把卡片标签原样输出到回复里（前端靠它渲染卡片）。" +
			"id 只能用返回值，不能自己编。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args createTodoArgs) (*mcp.CallToolResult, any, error) {
		var created rawTodo
		err := withTodoApp(ctx, gw, func() error {
			return gw.Post(ctx, todoBasePath+"/api/todos", map[string]any{"title": args.Title}, &created)
		})
		if err != nil {
			return nil, nil, todoFriendlyErr(err)
		}
		res, err := textResult(createTodoResult{
			Todo:       toTodoItem(created),
			CardPrompt: cardkit.PromptsFor(todoCardScope),
		})
		return res, nil, err
	})
}

// ---------- get_todo ----------

type getTodoArgs struct {
	ID int64 `json:"id" jsonschema:"待办 id"`
}

func registerGetTodo(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "get_todo",
		Description: "查看一条待办（id、标题、是否完成）。id 不存在时返回 404，用 list_todos 拿正确 id。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getTodoArgs) (*mcp.CallToolResult, any, error) {
		var t rawTodo
		err := withTodoApp(ctx, gw, func() error {
			return gw.Get(ctx, todoIDPath(args.ID), &t)
		})
		if err != nil {
			return nil, nil, todoFriendlyErr(err)
		}
		res, err := textResult(toTodoItem(t))
		return res, nil, err
	})
}

// ---------- toggle_todo ----------

type toggleTodoArgs struct {
	ID int64 `json:"id" jsonschema:"待办 id"`
}

func registerToggleTodo(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "toggle_todo",
		Description: "切换一条待办的完成状态（是切换而非设置，先确认当前状态）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args toggleTodoArgs) (*mcp.CallToolResult, any, error) {
		var t rawTodo
		err := withTodoApp(ctx, gw, func() error {
			return gw.Post(ctx, todoIDPath(args.ID)+"/toggle", nil, &t)
		})
		if err != nil {
			return nil, nil, todoFriendlyErr(err)
		}
		res, err := textResult(toTodoItem(t))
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
		Description: "删除一条待办，不可恢复；只是标记完成请用 toggle_todo。" +
			"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteTodoArgs) (*mcp.CallToolResult, any, error) {
		err := withTodoApp(ctx, gw, func() error {
			return gw.Delete(ctx, todoIDPath(args.ID), nil)
		})
		if err != nil {
			return nil, nil, todoFriendlyErr(err)
		}
		res, err := textResult(deleteTodoResult{OK: true})
		return res, nil, err
	})
}
