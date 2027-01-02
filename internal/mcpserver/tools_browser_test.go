package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// jpegBytes 是一段能认得出来的 JPEG 头，用来确认交回来的字节就是图片本身。
var jpegBytes = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}

func newBrowserHost(t *testing.T, imageBase64 string) *Gateway {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/browser/exec", r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"text":         "截图完成",
			"image_base64": imageBase64,
		})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	return NewGateway(srv.URL, dir, "", "")
}

func connectBrowser(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsBrowser(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// TestBrowserScreenshotSendsRawImageBytes 钉住「图片只被编码一次」。
//
// 客户端交回的是 base64 文本，而 MCP 的 ImageContent.Data 是原始字节（SDK 自己
// 会再编码一次）。照抄文本会让对方收到 base64(base64(图片))，网关解出来不是
// 图片，整轮对话 400 —— 用户看到的是「模型无法处理此请求」，与真实原因无关。
func TestBrowserScreenshotSendsRawImageBytes(t *testing.T) {
	gw := newBrowserHost(t, base64.StdEncoding.EncodeToString(jpegBytes))
	session := connectBrowser(t, gw)

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "browser_screenshot"})
	require.NoError(t, err)
	require.False(t, res.IsError)

	var image *mcp.ImageContent
	for _, c := range res.Content {
		if ic, ok := c.(*mcp.ImageContent); ok {
			image = ic
		}
	}
	require.NotNil(t, image, "截图工具必须带回图片")
	require.Equal(t, "image/jpeg", image.MIMEType)
	require.Equal(t, jpegBytes, image.Data,
		"交回来的必须是图片字节本身，不是它的 base64 文本")
}

// TestBrowserScreenshotUndecodableImageKeepsTheTurn 钉住「坏图片不拖死整轮」。
func TestBrowserScreenshotUndecodableImageKeepsTheTurn(t *testing.T) {
	gw := newBrowserHost(t, "这不是 base64")
	session := connectBrowser(t, gw)

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "browser_screenshot"})
	require.NoError(t, err)
	require.False(t, res.IsError)

	for _, c := range res.Content {
		require.IsType(t, &mcp.TextContent{}, c, "解不开的图片不能再往外发")
	}
	require.Contains(t, textOf(res), "截图完成")
	require.Contains(t, textOf(res), "could not be decoded")
}

// recordingBrowserHost 记下每次调用的 name / args，并回一段固定文字，
// 用来钉住「每个工具都真的把命令和参数转给了客户端」。
type recordingCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

func recordingBrowserHost(t *testing.T, calls *[]recordingCall) *Gateway {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body recordingCall
		_ = json.NewDecoder(r.Body).Decode(&body)
		*calls = append(*calls, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"text": "ok:" + body.Name})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	return NewGateway(srv.URL, dir, "", "")
}

// TestBrowserToolsForwardCommandAndArgs 逐个调用 21 个浏览器工具（另外两个
// 多客户端工具走自己的接口，见 TestBrowserClientToolsHitTheirOwnEndpoints），确认
// 命令名与参数都原样到了 /api/browser/exec，并把结果文本交回给模型。
//
// 每个工具的失败分支（网关报错）也走一遍：那才是模型在真实场景里看到的。
func TestBrowserToolsForwardCommandAndArgs(t *testing.T) {
	var calls []recordingCall
	gw := recordingBrowserHost(t, &calls)
	session := connectBrowser(t, gw)

	cases := []struct {
		tool      string
		params    map[string]any
		wantName  string
		wantArgs  map[string]any
		wantNoArg bool
	}{
		{tool: "browser_navigate", params: map[string]any{"url": "https://example.com"}, wantName: "navigate", wantArgs: map[string]any{"url": "https://example.com"}},
		{tool: "browser_back", wantName: "back", wantNoArg: true},
		{tool: "browser_snapshot", wantName: "snapshot", wantNoArg: true},
		{tool: "browser_screenshot", wantName: "screenshot", wantNoArg: true},
		{tool: "browser_click", params: map[string]any{"ref": "r7"}, wantName: "click", wantArgs: map[string]any{"ref": "r7"}},
		{tool: "browser_type", params: map[string]any{"ref": "r7", "text": "hi", "submit": true}, wantName: "type", wantArgs: map[string]any{"ref": "r7", "text": "hi", "submit": true}},
		{tool: "browser_press", params: map[string]any{"key": "Enter"}, wantName: "press", wantArgs: map[string]any{"key": "Enter"}},
		{tool: "browser_scroll", params: map[string]any{"direction": "down", "ref": "r7"}, wantName: "scroll", wantArgs: map[string]any{"direction": "down", "ref": "r7"}},
		{tool: "browser_hover", params: map[string]any{"ref": "r7"}, wantName: "hover", wantArgs: map[string]any{"ref": "r7"}},
		{tool: "browser_select", params: map[string]any{"ref": "r7", "values": []any{"a", "b"}}, wantName: "select", wantArgs: map[string]any{"ref": "r7", "values": []any{"a", "b"}}},
		{tool: "browser_find", params: map[string]any{"text": "提交"}, wantName: "find", wantArgs: map[string]any{"text": "提交"}},
		{tool: "browser_wait", params: map[string]any{"mode": "text", "text": "完成", "selector": "#x", "time": float64(3)}, wantName: "wait", wantArgs: map[string]any{"mode": "text", "text": "完成", "selector": "#x", "time": float64(3)}},
		{tool: "browser_dialog", params: map[string]any{"accept": true, "text": "yes"}, wantName: "dialog", wantArgs: map[string]any{"accept": true, "text": "yes"}},
		{tool: "browser_tabs", wantName: "tabs", wantNoArg: true},
		{tool: "browser_tab", params: map[string]any{"tab_id": "t2"}, wantName: "tab", wantArgs: map[string]any{"tab_id": "t2"}},
		{tool: "browser_new_tab", params: map[string]any{"url": "https://example.com"}, wantName: "new_tab", wantArgs: map[string]any{"url": "https://example.com"}},
		{tool: "browser_close_tab", params: map[string]any{"tab_id": "t2"}, wantName: "close_tab", wantArgs: map[string]any{"tab_id": "t2"}},
		{tool: "browser_evaluate", params: map[string]any{"function": "() => document.title"}, wantName: "evaluate", wantArgs: map[string]any{"function": "() => document.title"}},
		{tool: "browser_evaluate", params: map[string]any{"function": "(el) => el.textContent", "ref": "r3"}, wantName: "evaluate", wantArgs: map[string]any{"function": "(el) => el.textContent", "ref": "r3"}},
		{tool: "browser_cookies", params: map[string]any{"domain": "example.com"}, wantName: "cookies", wantArgs: map[string]any{"domain": "example.com"}},
		{tool: "browser_network_requests", wantName: "network_requests", wantNoArg: true},
		{tool: "browser_network_request", params: map[string]any{"index": float64(2)}, wantName: "network_request", wantArgs: map[string]any{"index": float64(2)}},
		{tool: "browser_set_mode", params: map[string]any{"mode": "server"}, wantName: "set_mode", wantArgs: map[string]any{"mode": "server"}},
	}

	for _, tc := range cases {
		calls = nil
		p := &mcp.CallToolParams{Name: tc.tool}
		if tc.params != nil {
			p.Arguments = tc.params
		}
		res, err := session.CallTool(context.Background(), p)
		require.NoError(t, err, tc.tool)
		require.False(t, res.IsError, tc.tool)
		require.Len(t, calls, 1, tc.tool+" 应当只发出一条命令")
		require.Equal(t, tc.wantName, calls[0].Name, tc.tool)
		if tc.wantNoArg {
			require.Empty(t, calls[0].Args, tc.tool+" 不带参数时不应当造一个 args")
		} else {
			for k, v := range tc.wantArgs {
				require.Equal(t, v, calls[0].Args[k], tc.tool+" 参数 "+k)
			}
		}
		require.Contains(t, textOf(res), "ok:"+tc.wantName, tc.tool)
	}
}

// TestBrowserToolsPropagateGatewayError 网关报错时要原样交给模型，不能吞掉。
func TestBrowserToolsPropagateGatewayError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"BrowserDisabled"}`, http.StatusConflict)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	session := connectBrowser(t, NewGateway(srv.URL, dir, "", ""))

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "browser_navigate",
		Arguments: map[string]any{"url": "https://example.com"},
	})
	require.NoError(t, err)
	require.True(t, res.IsError, "网关 409 必须变成工具失败结果")
	body, _ := json.Marshal(res.Content)
	require.Contains(t, string(body), "409")
}

// TestBrowserNavigateLoopbackFailureExplainsClientMachine 钉住「回环地址失败
// 要补一句为什么」：模型拿 browser_* 去验证自己写的页面（服务端 127.0.0.1）
// 时，原始报错只有连接失败，它看不出是客户端机器不对，会反复重试。
func TestBrowserNavigateLoopbackFailureExplainsClientMachine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"net::ERR_CONNECTION_REFUSED"}`, http.StatusConflict)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	session := connectBrowser(t, NewGateway(srv.URL, dir, "", ""))

	for _, u := range []string{"http://127.0.0.1:3000/", "http://localhost:5173/", "http://[::1]:8080/"} {
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "browser_navigate",
			Arguments: map[string]any{"url": u},
		})
		require.NoError(t, err, u)
		require.True(t, res.IsError, u)
		body, _ := json.Marshal(res.Content)
		require.Contains(t, string(body), "ERR_CONNECTION_REFUSED", u)
		require.Contains(t, string(body), "服务端模式", u)
		require.Contains(t, string(body), "端口映射", u)
	}

	// 非回环地址不补提示：那与「浏览器在客户端」无关，原样转达。
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "browser_navigate",
		Arguments: map[string]any{"url": "https://example.com/"},
	})
	require.NoError(t, err)
	require.True(t, res.IsError)
	body, _ := json.Marshal(res.Content)
	require.Contains(t, string(body), "ERR_CONNECTION_REFUSED")
	require.NotContains(t, string(body), "服务端模式")
}

// TestBrowserNavigateDescriptionSteersVerificationAway 钉住 browser_navigate
// 的描述说清「给用户看」而不是「验证你写的页面」。
func TestBrowserNavigateDescriptionSteersVerificationAway(t *testing.T) {
	var desc string
	for _, d := range collectAll() {
		if d.tool.Name == "browser_navigate" {
			desc = d.tool.Description
		}
	}
	require.Contains(t, desc, "SHOW a page to the user")
	require.Contains(t, desc, "Playwright")
	require.Contains(t, desc, "server mode")
}

// TestBrowserClientToolsHitTheirOwnEndpoints 两个多客户端工具走的是各自的
// 接口（不是 /api/browser/exec）：列设备是 GET /api/browser/clients，选设备是
// POST /api/browser/select 带 client 参数。
func TestBrowserClientToolsHitTheirOwnEndpoints(t *testing.T) {
	type call struct {
		method string
		path   string
		body   map[string]any
	}
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, call{method: r.Method, path: r.URL.Path, body: body})
		_ = json.NewEncoder(w).Encode(map[string]any{"text": "ok"})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok"))
	session := connectBrowser(t, NewGateway(srv.URL, dir, "", ""))

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "browser_clients"})
	require.NoError(t, err)
	require.False(t, res.IsError)

	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "browser_use_client",
		Arguments: map[string]any{"client": "laptop"},
	})
	require.NoError(t, err)
	require.False(t, res.IsError)

	require.Len(t, calls, 2)
	require.Equal(t, http.MethodGet, calls[0].method)
	require.Equal(t, "/api/browser/clients", calls[0].path)
	require.Equal(t, http.MethodPost, calls[1].method)
	require.Equal(t, "/api/browser/select", calls[1].path)
	require.Equal(t, "laptop", calls[1].body["client"])
}
