package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 浏览器工具：驱动桌面客户端左栏的「浏览器」页签（一个 Electron <webview>）。
//
// 真正的动作在客户端里执行，主进程只做中转：这里的每个工具都是把一条命令
// POST 给 /api/browser/exec，然后等结果。见 docs/plans/2026-12-17-client-browser-design.md。
//
// 两个刻意的设计（工具描述里也要说清，否则模型会绕远路）：
//   - 动作类工具把最新页面快照一起带回来，不必再单独调 browser_snapshot；
//   - 不提供 browser_wait：每个动作等到页面停稳才返回。

func init() {
	register(toolsBrowser)
}

type browserExecResponse struct {
	Text        string `json:"text"`
	ImageBase64 string `json:"image_base64"`
}

type browserNavigateArgs struct {
	URL string `json:"url" jsonschema:"要打开的网址（http 或 https）"`
}

type browserClickArgs struct {
	Ref string `json:"ref" jsonschema:"快照里元素的编号，例如 r7"`
}

type browserTypeArgs struct {
	Ref    string `json:"ref" jsonschema:"要填写的输入框在快照里的编号"`
	Text   string `json:"text" jsonschema:"要填进去的文字"`
	Submit bool   `json:"submit,omitempty" jsonschema:"填完是否按回车提交，默认否"`
}

type browserPressArgs struct {
	Key string `json:"key" jsonschema:"按下的键：Enter、Escape、Tab、ArrowUp、ArrowDown、ArrowLeft、ArrowRight、Backspace"`
}

type browserScrollArgs struct {
	Direction string `json:"direction,omitempty" jsonschema:"滚动方向：down（默认）或 up"`
	Ref       string `json:"ref,omitempty" jsonschema:"可选：滚到这个元素所在的编号处"`
}

type browserScrollParams struct {
	Direction string `json:"direction,omitempty"`
	Ref       string `json:"ref,omitempty"`
}

type browserEmptyArgs struct{}

// browserExec 把一条命令交给主进程中转，等客户端执行完。
func browserExec(ctx context.Context, gw *Gateway, name string, args any) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		"name": name,
		"args": args,
	}, &out)
	return out, err
}

func toolsBrowser(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "browser_navigate",
		Description: "Open a URL in the user's browser tab and return the page snapshot. " +
			"The browser runs in the user's desktop client; if no client has the Browser tab open the call fails " +
			"and tells the user to open it. Only http and https are allowed. " +
			"A 127.0.0.1 / localhost URL is treated as a service on the SERVER: when the browser tab runs on " +
			"another machine the server registers a port mapping and opens the client's local port instead " +
			"(a port that cannot be mapped is refused with the reason).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserNavigateArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "navigate", map[string]any{"url": args.URL})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_back",
		Description: "Go back one page in the browser tab and return the page snapshot.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "back", nil)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_snapshot",
		Description: "Read the current page without changing it: url, title, visible text, and a numbered list " +
			"of the interactive elements (links, buttons, inputs). The numbers (refs) are what browser_click and " +
			"browser_type take. Every action tool already returns a fresh snapshot, so you only need this to " +
			"look again after something changed on its own.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "snapshot", nil)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_screenshot",
		Description: "Capture a JPEG screenshot of the browser tab. Use it only when the text snapshot is not " +
			"enough (layout, images, canvas). Models that cannot see images receive a note instead of the picture.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "screenshot", nil)
		if err != nil {
			return nil, nil, err
		}
		if out.ImageBase64 == "" {
			res, err := textResult(map[string]any{"text": out.Text})
			return res, nil, err
		}
		// ImageContent.Data is base64-encoded bytes on the wire (the SDK writes
		// it straight into the JSON string), so the base64 text goes in as-is.
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: out.Text},
				&mcp.ImageContent{MIMEType: "image/jpeg", Data: []byte(out.ImageBase64)},
			},
		}, nil, nil
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_click",
		Description: "Click an element in the browser tab by its ref from the last snapshot, then return the " +
			"updated snapshot. The click is dispatched inside the page, so it does not steal the user's keyboard focus.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserClickArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "click", map[string]any{"ref": args.Ref})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_type",
		Description: "Type text into an input in the browser tab (by ref), then return the updated snapshot. " +
			"Set submit to true to press Enter afterwards. Works with React/Vue controlled inputs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserTypeArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "type", map[string]any{
			"ref": args.Ref, "text": args.Text, "submit": args.Submit,
		})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_press",
		Description: "Press a key in the browser tab (Enter, Escape, Tab, arrow keys, Backspace), then return the " +
			"updated snapshot. Useful for dismissing dialogs or confirming a form.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserPressArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "press", map[string]any{"key": args.Key})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_scroll",
		Description: "Scroll the browser tab down (default) or up, or bring a specific ref into view, then return " +
			"the updated snapshot. Use it when the content you need is not in the current snapshot.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserScrollArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "scroll", map[string]any{
			"direction": args.Direction, "ref": args.Ref,
		})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{"text": out.Text})
		return res, nil, err
	})
}
