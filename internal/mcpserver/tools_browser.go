package mcpserver

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 浏览器工具：驱动桌面客户端左栏的「浏览器」页签（一个 Electron <webview>）。
//
// 真正的动作在客户端里执行，主进程只做中转：这里的每个工具都是把一条命令
// POST 给 /api/browser/exec，然后等结果。见 docs/plans/2026-12-17-client-browser-design.md。
//
// 两个刻意的设计（工具描述里也要说清，否则模型会绕远路）：
//   - 动作类工具把最新页面快照一起带回来，不必再单独调 browser_snapshot；
//   - 有时候页面是异步渲染的（点完要等接口回来），所以给了 browser_wait：
//     等文字出现 / 消失、等某个元素出现、等一段时间。每个动作只等「页面停稳」。
//
// 桌面端现在把动作交给主进程经 CDP 执行（真实输入事件、能答弹窗、能看到
// 请求）；安卓端仍在页面里跑脚本，所以那几样只有桌面端有（工具描述里写明）。

func init() {
	register(toolsBrowser)
}

// 与客户端约定的载荷键名（JSON 字段名），集中在这里免得散落的字面量各写一份。
const (
	keyName = "name"
	keyArgs = "args"
	keyText = "text"
	keyRef  = "ref"
)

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

type browserEmptyArgs struct{}

type browserHoverArgs struct {
	Ref string `json:"ref" jsonschema:"要悬停的元素在快照里的编号"`
}

type browserSelectArgs struct {
	Ref    string   `json:"ref" jsonschema:"下拉框在快照里的编号"`
	Values []string `json:"values" jsonschema:"要选的值或可见文字（可多选，多选时全部选中）"`
}

type browserFindArgs struct {
	Text string `json:"text" jsonschema:"要按文字找的内容（匹配元素的可见文字或 aria-label，包含即可）"`
}

type browserWaitArgs struct {
	Mode     string  `json:"mode" jsonschema:"等什么：text（默认，等文字出现）、textGone（等文字消失）、selector（等某元素出现）、time（等一段时间）"`
	Text     string  `json:"text,omitempty" jsonschema:"text / textGone 时要等的文字"`
	Selector string  `json:"selector,omitempty" jsonschema:"selector 模式时的 CSS 选择器"`
	Time     float64 `json:"time,omitempty" jsonschema:"time 模式时等几秒（最多 30）"`
}

type browserDialogArgs struct {
	Accept bool   `json:"accept" jsonschema:"true 表示确认（确定 / OK），false 表示取消"`
	Text   string `json:"text,omitempty" jsonschema:"prompt 弹窗里要填的文字"`
}

type browserTabArgs struct {
	TabID string `json:"tab_id" jsonschema:"标签编号（browser_tabs 列出的，例如 t2）"`
}

type browserNewTabArgs struct {
	URL string `json:"url,omitempty" jsonschema:"可选：新标签要打开的网址（http 或 https）。不填就开一个空白标签"`
}

type browserEvaluateArgs struct {
	Function string `json:"function" jsonschema:"() => { /* code */ } 或 (element) => { /* code */ }（传了 ref 时函数会收到那个元素）。必须是一个表达式或函数，语句块不行"`
	Ref      string `json:"ref,omitempty" jsonschema:"可选：快照里元素的编号（例如 r7）。传了就把它作为第一个参数交给函数"`
}

type browserCookiesArgs struct {
	Domain string `json:"domain,omitempty" jsonschema:"可选：只看这个域名（含子域名）的 Cookie；不传就是当前页面的站点"`
}

type browserNetworkRequestArgs struct {
	Index int `json:"index" jsonschema:"请求编号（browser_network_requests 列出的，从 1 开始）"`
}

// browserExec 把一条命令交给主进程中转，等客户端执行完。
//
// 发给哪台设备由主进程决定（这次会话选中的那台；只有一台在线时就是它）。
// 选中的那台离线、或者多台在线却还没选过，主进程回 409 并在文本里列出
// 可用设备，模型据此重选或去问用户。
func browserExec(ctx context.Context, gw *Gateway, name string, args any) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: name,
		keyArgs: args,
	}, &out)
	return out, err
}

// browserNavigateError 给 browser_navigate 的失败补一句原因提示。
//
// 模型常拿这套工具去「验证自己刚写的页面」：开的是服务端本机地址
// （127.0.0.1 / localhost），可浏览器在用户客户端里跑，那个地址是用户这台
// 机器的，打不开。原始报错只有 ERR_CONNECTION_REFUSED，模型看不出是这么
// 回事，会反复重试。这里只在回环地址失败时补一句，别的情况原样返回。
//
// 注意：回环 / 内网地址在客户端模式下会由服务端自动切到服务端模式（见
// internal/plugin/browser 的 Exec），所以这条提示只在切换失败（比如安卓端
// 没有服务端模式）时才会出现。
func browserNavigateError(rawURL string, err error) error {
	if err == nil || !isLoopbackURL(rawURL) {
		return err
	}
	return fmt.Errorf("%w（提示：%s 是回环地址。桌面客户端可以在「更多」菜单里切到服务端模式，"+
		"让请求从服务端发出；安卓端没有服务端模式，只能在端口映射面板建一条映射后再打开）", err, rawURL)
}

// isLoopbackURL 报告网址的主机是不是回环地址（127.0.0.0/8、::1、localhost）。
func isLoopbackURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// browserClients 列出当前可用的客户端（browser_clients）。
func browserClients(ctx context.Context, gw *Gateway) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Get(ctx, "/api/browser/clients", &out)
	return out, err
}

// browserUseClient 把这次会话的目标定为某台设备（browser_use_client）。
func browserUseClient(ctx context.Context, gw *Gateway, client string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/select", map[string]any{"client": client}, &out)
	return out, err
}

type browserUseClientArgs struct {
	Client string `json:"client" jsonschema:"客户端编号（browser_clients 里列出的短编号）或名字"`
}

type browserSetModeArgs struct {
	Mode string `json:"mode" jsonschema:"网络模式：client（请求从用户设备发出）或 server（请求经隧道从服务端发出，能访问服务端的 127.0.0.1 与内网）"`
}

// browserSetMode 切换浏览器页签的网络模式（client / server）。
func browserSetMode(ctx context.Context, gw *Gateway, mode string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "set_mode",
		keyArgs: map[string]any{"mode": mode},
	}, &out)
	return out, err
}

func toolsBrowser(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "browser_clients",
		Description: "List the clients that can run the browser: short id, name (the machine's hostname / " +
			"phone model), platform, whether the Browser tab is open, and its network mode (client / " +
			"server). The browser lives in the user's client, and several clients can be connected at " +
			"once. Call this first when you need to know which client to drive, or to offer the user a " +
			"choice (write an ask card whose options are these clients' names). With exactly one client " +
			"connected there is nothing to choose — the other browser tools already go to it. Read-only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserClients(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_use_client",
		Description: "Pick which client the browser tools drive in THIS conversation. Every later browser " +
			"tool goes to that client until you pick another one. Pass the short id or the name from " +
			"browser_clients. If the picked client has no Browser tab open the server asks it to open one " +
			"when the next command runs. With several clients connected and none picked, browser tools " +
			"refuse rather than guess (clicking buttons on the wrong machine is not recoverable).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserUseClientArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserUseClient(ctx, gw, args.Client)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_set_mode",
		Description: "Switch the browser tab's network mode. 'client': requests leave from the user's device " +
			"(127.0.0.1 is that device). 'server': requests leave from the server through a tunnel " +
			"(127.0.0.1 and the server's private network are reachable; all traffic goes over the " +
			"server's bandwidth). The page reloads when the mode changes. Only the desktop client " +
			"supports server mode. browser_navigate already switches to server mode automatically " +
			"for loopback / private-network addresses — call this only when you want to switch for " +
			"some other reason (e.g. an internal hostname the user asks you to open).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserSetModeArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserSetMode(ctx, gw, args.Mode)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_navigate",
		Description: "Open a URL in the user's browser tab and return the page snapshot. " +
			"Use this to SHOW a page to the user in their own browser. " +
			"The browser has two network modes: client mode (requests leave from the user's device; " +
			"127.0.0.1 is that device) and server mode (requests leave from the server through a tunnel; " +
			"127.0.0.1 and the server's private network are reachable). Navigating to a loopback or " +
			"private-network address while the client is in client mode switches it to server mode " +
			"automatically (the page reloads, the returned text says so). Public addresses never " +
			"change the user's mode. To check layout / click through a flow of a page you are building, " +
			"a headless browser MCP (Playwright, agent-browser) running on the server is still the " +
			"better fit — it does not disturb the user's tab. " +
			"If the target client has no Browser tab open the server " +
			"asks it to open one automatically (so the user sees the page). Which client is the target: " +
			"the one browser_use_client picked for this conversation, or the only connected one. It only " +
			"fails when no client is connected at all. Only http and https are allowed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserNavigateArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "navigate", map[string]any{"url": args.URL})
		if err != nil {
			return nil, nil, browserNavigateError(args.URL, err)
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name:        "browser_back",
		Description: "Go back one page in the browser tab and return the page snapshot.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "back", nil)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_snapshot",
		Description: "Read the current page without changing it: url, title, then a tree of the page. " +
			"On desktop the tree is an accessibility tree: nested lines like `- button \"提交\" [ref=r3]`, " +
			"with roles, names and states ([selected] [checked] [disabled] [expanded] [level=2]), " +
			"the link target (/url:) and input hints (/placeholder:). The `[ref=rN]` numbers are what " +
			"browser_click and browser_type take. The whole page is listed, not just what fits the " +
			"screen (capped at 200 actionable elements + 800 lines + 2000 chars of text; the tree " +
			"ends with a note when it was cut short). On Android the snapshot is a flat list instead " +
			"(the WebView cannot expose an accessibility tree). Every action tool already returns a " +
			"fresh snapshot, so you only need this to look again after something changed on its own.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "snapshot", nil)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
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
			res, terr := textResult(map[string]any{keyText: out.Text})
			return res, nil, terr
		}
		// ImageContent.Data 是「原始字节」：SDK 序列化时会自己做一次 base64
		// （go-sdk content.go 的 imageAudioWire 把 []byte 直接交给 json.Marshal）。
		// 把已经编码好的字符串塞进去会得到 base64(base64(图片))，网关解出来
		// 不是图片，整轮请求 400（code 11133），提示语还谎称「对话内容模型不接受」。
		raw, err := base64.StdEncoding.DecodeString(out.ImageBase64)
		if err != nil {
			// 客户端交回的不是合法 base64：只把文字交回去，并说明图片丢了，
			// 不要让一次截图把整轮对话带死。
			text := out.Text + "\n(the screenshot could not be decoded and was not sent)"
			res, err := textResult(map[string]any{keyText: text})
			return res, nil, err
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: out.Text},
				&mcp.ImageContent{MIMEType: "image/jpeg", Data: raw},
			},
		}, nil, nil
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_click",
		Description: "Click an element in the browser tab by its ref from the last snapshot, then return the " +
			"updated snapshot. On desktop this is a real mouse click at the element's position: it fails " +
			"(and says what is in the way) when another element covers it or it is disabled.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserClickArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "click", map[string]any{keyRef: args.Ref})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_type",
		Description: "Type text into an input in the browser tab (by ref), then return the updated snapshot. " +
			"It replaces what is in the field. Set submit to true to press Enter afterwards. " +
			"Works with React/Vue controlled inputs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserTypeArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "type", map[string]any{
			keyRef: args.Ref, keyText: args.Text, "submit": args.Submit,
		})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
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
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_scroll",
		Description: "Scroll the browser tab down (default) or up, or bring a specific ref into view, then return " +
			"the updated snapshot. Use it when the content you need is not in the current snapshot.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserScrollArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "scroll", map[string]any{
			"direction": args.Direction, keyRef: args.Ref,
		})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	initBrowserExtraTools(srv, gw)
}

// ── 下面 5 个是「换到 CDP 执行层」时一起补上的：等待、弹窗、按文字找元素、
//    下拉框、悬浮。它们都是「真实网站上用不了一期那 8 个工具」的原因。 ──

// browserHover 悬浮到元素上：把鼠标停在它上面（「悬停才展开的菜单」靠它）。
func browserHover(ctx context.Context, gw *Gateway, ref string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "hover",
		keyArgs: map[string]any{keyRef: ref},
	}, &out)
	return out, err
}

// browserSelect 选中下拉框里的一个（或多个）选项。
func browserSelect(ctx context.Context, gw *Gateway, ref string, values []string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "select",
		keyArgs: map[string]any{keyRef: ref, "values": values},
	}, &out)
	return out, err
}

// browserFind 按文字找元素：不用看快照编号，按「按钮上的字」找。
func browserFind(ctx context.Context, gw *Gateway, text string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "find",
		keyArgs: map[string]any{keyText: text},
	}, &out)
	return out, err
}

// browserWait 等一件事发生：文字出现 / 消失、元素出现、或经过一段时间。
func browserWait(ctx context.Context, gw *Gateway, args map[string]any) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "wait",
		keyArgs: args,
	}, &out)
	return out, err
}

// browserDialog 回答页面上正等着的弹窗（alert / confirm / prompt）。
func browserDialog(ctx context.Context, gw *Gateway, accept bool, text string) (browserExecResponse, error) {
	payload := map[string]any{"accept": accept}
	if text != "" {
		payload[keyText] = text
	}
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "dialog",
		keyArgs: payload,
	}, &out)
	return out, err
}

// browserTabs 列出当前所有标签（编号、标题、网址、是不是当前那个）。
func browserTabs(ctx context.Context, gw *Gateway) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{keyName: "tabs"}, &out)
	return out, err
}

// browserTab 切到某个标签（按编号），之后所有动作都作用在它上面。
func browserTab(ctx context.Context, gw *Gateway, tabID string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "tab",
		keyArgs: map[string]any{"tab_id": tabID},
	}, &out)
	return out, err
}

// browserNewTab 新开一个标签（可以带一个网址）。
func browserNewTab(ctx context.Context, gw *Gateway, url string) (browserExecResponse, error) {
	payload := map[string]any{}
	if url != "" {
		payload["url"] = url
	}
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "new_tab",
		keyArgs: payload,
	}, &out)
	return out, err
}

// browserCloseTab 关掉一个标签。
func browserCloseTab(ctx context.Context, gw *Gateway, tabID string) (browserExecResponse, error) {
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "close_tab",
		keyArgs: map[string]any{"tab_id": tabID},
	}, &out)
	return out, err
}

// browserEvaluate 在页面里跑一段模型给的脚本（browser_evaluate）。
func browserEvaluate(ctx context.Context, gw *Gateway, code, ref string) (browserExecResponse, error) {
	payload := map[string]any{"function": code}
	if ref != "" {
		payload[keyRef] = ref
	}
	var out browserExecResponse
	err := gw.Post(ctx, "/api/browser/exec", map[string]any{
		keyName: "evaluate",
		keyArgs: payload,
	}, &out)
	return out, err
}

// initBrowserExtraTools 注册浏览器的交互类工具（hover/select/find/wait/dialog/tabs/…）。
// 每个工具就是一条 addTool + 一次 browser* 调用的直线流程，拆开只会多传 gw。
//
//nolint:gocognit,gocyclo // 一串独立工具声明，分支来自每个工具各自的错误处理
func initBrowserExtraTools(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "browser_hover",
		Description: "Move the mouse onto an element (by ref from the last snapshot) and return the updated " +
			"snapshot. Use it for menus and tooltips that only appear on hover — a click is not the same thing. " +
			"Desktop only: Android has no real mouse, so it dispatches the hover events in the page.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserHoverArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserHover(ctx, gw, args.Ref)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_select",
		Description: "Pick an option (or several) in a <select> dropdown, by value or by the visible option text, " +
			"then return the updated snapshot. Use this instead of clicking options one by one.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserSelectArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserSelect(ctx, gw, args.Ref, args.Values)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_find",
		Description: "Find an element by its visible text (button label, link text, input placeholder) instead of " +
			"reading a ref off the snapshot. Returns a ref you can pass to browser_click / browser_type. " +
			"No match or several matches both fail and list the candidates — say something more specific.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserFindArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserFind(ctx, gw, args.Text)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_wait",
		Description: "Wait for something on the page before looking again: mode=text waits for the text to appear, " +
			"textGone for it to disappear, selector for a CSS selector to appear, time for a number of seconds " +
			"(max 30). Use it after an action that renders asynchronously (a submit that loads results, a " +
			"captcha countdown) — the snapshot returned by an action is taken right after it, so it may still " +
			"show the old page. Returns the fresh snapshot once the condition holds.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserWaitArgs) (*mcp.CallToolResult, any, error) {
		payload := map[string]any{"mode": args.Mode}
		if args.Text != "" {
			payload[keyText] = args.Text
		}
		if args.Selector != "" {
			payload["selector"] = args.Selector
		}
		if args.Time > 0 {
			payload["time"] = args.Time
		}
		out, err := browserWait(ctx, gw, payload)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_dialog",
		Description: "Answer the page dialog (alert / confirm / prompt) that is blocking the page. The browser " +
			"cannot do anything else while a dialog is open, so an action that runs into one fails and tells you " +
			"to call this. accept=true confirms (OK), accept=false cancels; text is the reply for a prompt. " +
			"Desktop only: Android cannot see page dialogs.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserDialogArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserDialog(ctx, gw, args.Accept, args.Text)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_tabs",
		Description: "List the browser tabs: id, title, url, and which one is active. Every other browser tool acts on " +
			"the ACTIVE tab, so call this first after a link opened a new tab (browser_click tells you when it did), " +
			"then switch with browser_tab. Read-only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserTabs(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_tab",
		Description: "Switch to a tab by its id (from browser_tabs) and return that page's snapshot. Every later " +
			"action acts on the tab you switched to. Use it to get back to a page after a link opened a new tab, " +
			"or to move between two pages you have open.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserTabArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserTab(ctx, gw, args.TabID)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_new_tab",
		Description: "Open a new browser tab (optionally at a URL) and switch to it. Returns the new tab's snapshot. " +
			"Use it to keep one page open while you work on another. The tab limit is 8 — at the limit the call " +
			"fails and says so.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserNewTabArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserNewTab(ctx, gw, args.URL)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_close_tab",
		Description: "Close a browser tab by its id (from browser_tabs) and return the snapshot of the tab that " +
			"becomes active. Closing the last tab leaves a blank tab instead of an empty panel.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserTabArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserCloseTab(ctx, gw, args.TabID)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_evaluate",
		Description: "Run a JavaScript expression in the page and return its value as JSON text. " +
			"`function` is a string: `() => { ... }` or `(element) => { ... }` (pass `ref` to have the " +
			"element handed to the function; it is looked up by the snapshot's ref). " +
			"Use it to read data the snapshot does not carry (attributes, computed styles, app state) " +
			"or to do one step the other tools cannot. It must be an expression or a function — a " +
			"statement block is a SyntaxError. On desktop an async function / returned promise is " +
			"awaited; on Android only synchronous scripts work (await the condition with browser_wait " +
			"first). Only JSON-representable values come back — a DOM node is described in words, a " +
			"circular structure is an error. The result is capped at 8000 characters and the call does " +
			"NOT return a snapshot (call browser_snapshot if you want to look at the page). " +
			"Scripts run with the site's own cookies and login state.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserEvaluateArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserEvaluate(ctx, gw, args.Function, args.Ref)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	// 下面三个是「用 browser_evaluate 做不到」的：页面里读不到 HttpOnly 的
	// Cookie，也看不到接口的状态码、请求头、响应体。只有主进程（CDP / 存储
	// 分区）能拿到，所以单独做成工具。桌面端才有，安卓端会回一句做不到。
	addTool(srv, &mcp.Tool{
		Name: "browser_cookies",
		Description: "Read the browser tab's cookies for the CURRENT SITE (every path — cookies scoped to " +
			"/admin are included too) — including HttpOnly ones, which document.cookie in browser_evaluate " +
			"cannot see. Refuses when the page is not an http/https page (about:blank, an error page): there " +
			"is no site to scope to. This is the browser tab's OWN storage partition, not ClawBench's own login " +
			"session (that one is not reachable from here). Returns name=value with domain, path and flags " +
			"(HttpOnly / Secure / SameSite), capped in length. Pass domain to narrow the current site's cookies " +
			"to one domain (subdomains included). Desktop only: Android cannot read them.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserCookiesArgs) (*mcp.CallToolResult, any, error) {
		payload := map[string]any{}
		if args.Domain != "" {
			payload["domain"] = args.Domain
		}
		out, err := browserExec(ctx, gw, "cookies", payload)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_network_requests",
		Description: "List the network requests the page has made SINCE THE DRIVER ATTACHED (the first browser " +
			"tool call in this tab; requests from before that are not recorded) — method, status, URL; " +
			"newest last, capped at 200. Use it to find out whether an action's API call failed (500, " +
			"401, 404) — browser_evaluate can only see resource URLs, not status codes or response bodies. " +
			"Indexes shift as new requests arrive: take the detail right after listing. " +
			"Pass an index to browser_network_request for the headers and body. Desktop only. Read-only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ browserEmptyArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "network_requests", nil)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "browser_network_request",
		Description: "Show one network request in full: method, URL, status, request headers, response headers " +
			"and the response body (text, capped at 4000 chars; binary bodies are not shown). Index comes from " +
			"browser_network_requests. Desktop only. Read-only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args browserNetworkRequestArgs) (*mcp.CallToolResult, any, error) {
		out, err := browserExec(ctx, gw, "network_request", map[string]any{"index": args.Index})
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(map[string]any{keyText: out.Text})
		return res, nil, err
	})
}
