package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 凭证工具：给第三方 CLI 使用。真正的替换、请求与命令执行都在主进程里完成，
// MCP 子进程只传参数、收脱敏后的文本；真实凭证值不经过这里。
//
// 工具名与内置智能体的工具一致（secret_list / secret_http / secret_run），
// 两边的说明也保持一致，避免同一个能力在不同后端说法不同。

func init() {
	register(toolsSecrets)
}

type secretToolText struct {
	Text    string `json:"text"`
	IsError bool   `json:"isError"`
}

type secretHTTPArgs struct {
	Method  string            `json:"method,omitempty" jsonschema:"HTTP 方法（GET、POST、PUT、DELETE 等），默认 GET"`
	URL     string            `json:"url" jsonschema:"请求地址，可包含 $NAME 或 ${NAME|url} / ${NAME|path} 占位符"`
	Headers map[string]string `json:"headers,omitempty" jsonschema:"可选请求头，值里可以包含 $NAME 占位符"`
	Body    string            `json:"body,omitempty" jsonschema:"可选请求体，可包含 $NAME 或 ${NAME|json} 占位符"`
	Timeout int               `json:"timeout,omitempty" jsonschema:"超时秒数，默认 30，最长 300"`
}

type secretRunArgs struct {
	Command     string   `json:"command" jsonschema:"要执行的 shell 命令；保存的凭证会作为环境变量注入，用 $NAME 引用"`
	Description string   `json:"description" jsonschema:"一句话说明这条命令做什么，显示在工具卡片上"`
	Secrets     []string `json:"secrets,omitempty" jsonschema:"可选：只注入这些凭证名；不填则注入全部已保存凭证"`
	Timeout     int      `json:"timeout,omitempty" jsonschema:"超时秒数，不填用默认值，最长 300"`
}

type secretRequestArgs struct {
	Name        string `json:"name" jsonschema:"凭证名（大写字母、数字、下划线），例如 OPENAI_API_KEY"`
	Description string `json:"description" jsonschema:"这个凭证是做什么用的，保存后给 AI 看"`
	Reason      string `json:"reason" jsonschema:"现在为什么需要它，显示在给用户的输入卡片上"`
}

func toolsSecrets(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "secret_list",
		Description: "List the saved credentials: their names and what each one is for. " +
			"The actual secret values are never returned. Reference a credential as $NAME.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		var out secretToolText
		if err := gw.Get(ctx, "/api/secrets/tools/list", &out); err != nil {
			return nil, nil, err
		}
		return secretTextResult(out), nil, nil
	})

	addTool(srv, &mcp.Tool{
		Name: "secret_http",
		Description: "Send an HTTP request. The url, header values and body may contain credential placeholders: " +
			"$NAME or ${NAME} inserts the raw value; ${NAME|url} URL-query-encodes it; ${NAME|path} encodes it for " +
			"a URL path segment; ${NAME|json} escapes it for use inside a JSON string value. Same-origin redirects " +
			"are followed; cross-origin redirects are returned as a 3xx with Location. Response headers and body " +
			"are returned with credential values scrubbed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args secretHTTPArgs) (*mcp.CallToolResult, any, error) {
		var out secretToolText
		if err := gw.Post(ctx, "/api/secrets/tools/http", args, &out); err != nil {
			return nil, nil, err
		}
		return secretTextResult(out), nil, nil
	})

	addTool(srv, &mcp.Tool{
		Name: "secret_run",
		Description: "Run a shell command in the working directory with saved credentials injected as " +
			"environment variables (reference them as $NAME). By default all saved credentials are injected; " +
			"pass `secrets` to inject only the listed names. Credential values in the output are replaced " +
			"with [已隐藏:NAME] before the output is returned to you. Runs with /bin/sh -c.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args secretRunArgs) (*mcp.CallToolResult, any, error) {
		var out secretToolText
		if err := gw.Post(ctx, "/api/secrets/tools/run", args, &out); err != nil {
			return nil, nil, err
		}
		return secretTextResult(out), nil, nil
	})

	addTool(srv, &mcp.Tool{
		Name: "secret_request",
		Description: "Ask the user to provide a credential that is not saved yet (an API key, token or password). " +
			"A masked input card appears in the UI; the user's value is stored directly and never returned to you. " +
			"You only receive whether it was saved. Use this instead of asking the user to paste secrets into chat.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args secretRequestArgs) (*mcp.CallToolResult, any, error) {
		var out secretToolText
		if err := gw.Post(ctx, "/api/secrets/tools/request", args, &out); err != nil {
			return nil, nil, err
		}
		return secretTextResult(out), nil, nil
	})
}

func secretTextResult(out secretToolText) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: out.IsError,
		Content: []mcp.Content{&mcp.TextContent{Text: out.Text}},
	}
}
