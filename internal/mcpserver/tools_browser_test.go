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
	return NewGateway(srv.URL, dir)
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
