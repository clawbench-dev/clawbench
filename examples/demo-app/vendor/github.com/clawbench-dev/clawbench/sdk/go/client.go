package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxResponseBytes 是一次平台响应的读取上限。
//
// 应用不该把平台当文件服务器：超过这个量的响应几乎一定是用错了接口（例如把
// 一个文件塞进通知），直接截断并让解码失败，比把内存吃满好。
const maxResponseBytes = 4 << 20

// Client 是应用回调平台的客户端。
//
// 它绑定的是**这一次请求**：平台地址、作用域令牌、项目都来自平台注入的头。所以
// 不要把它存成全局变量——不同请求的头可能不同（多项目、多实例）。
type Client struct {
	// BaseURL 是平台地址（不带结尾斜杠），例如 http://127.0.0.1:20000。
	BaseURL string
	// Token 是应用级作用域令牌。
	Token string
	// Project 是这次请求所属的项目路径；可以为空。
	Project string
	// HTTP 允许调用方替换传输（测试、代理、超时）。为 nil 时用默认值。
	HTTP *http.Client
}

// New 直接构造一个客户端。一般用 FromRequest；这个留给测试或平台外的场景。
func New(baseURL, token, project string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   strings.TrimSpace(token),
		Project: strings.TrimSpace(project),
		HTTP:    &http.Client{Timeout: 130 * time.Second},
	}
}

// FromRequest 从平台转发进来的请求里取出平台地址、令牌与项目。
//
// 缺任何一个头都返回错误，**不做默认值兜底**：写死平台地址会在平台换端口时静默
// 失效（应用能起来，但一调平台就超时），那种故障比"启动时明确报错"难查得多。
func FromRequest(r *http.Request) (*Client, error) {
	if r == nil {
		return nil, errors.New("app: nil request")
	}
	base := strings.TrimSpace(r.Header.Get(HeaderPlatform))
	if base == "" {
		return nil, fmt.Errorf("app: %s is missing: this request did not come through ClawBench", HeaderPlatform)
	}
	token := strings.TrimSpace(r.Header.Get(HeaderToken))
	if token == "" {
		return nil, fmt.Errorf("app: %s is missing: this request did not come through ClawBench", HeaderToken)
	}
	return New(base, token, Project(r)), nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// Call 调一次平台接口。
//
// path 必须以 /api/apps/ 开头：这个客户端只该访问应用相关的接口，放开任意路径
// 等于让一个应用拿着自己的令牌去打平台的其它 API。
//
// body 为 nil 表示不带请求体；out 为 nil 表示不关心响应体。
func (c *Client) Call(ctx context.Context, method, path string, body, out any) error {
	if c == nil {
		return errors.New("app: nil client")
	}
	if c.BaseURL == "" {
		return errors.New("app: platform base URL is empty")
	}
	if !strings.HasPrefix(path, "/api/apps/") {
		return fmt.Errorf("app: refusing to call %q: only /api/apps/ endpoints are allowed", path)
	}

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("app: encode request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return fmt.Errorf("app: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set(HeaderToken, c.Token)
	}
	if c.Project != "" {
		req.Header.Set(HeaderProject, c.Project)
	}
	return c.do(req, out)
}

// do 发送请求并按状态码解码响应。JSON 与 multipart 两条路径共用。
func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("app: call %s: %w", req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("app: read %s: %w", req.URL.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeError(resp.StatusCode, data)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("app: decode %s: %w", req.URL.Path, err)
		}
	}
	return nil
}

func (c *Client) post(ctx context.Context, path string, body, out any) error {
	return c.Call(ctx, http.MethodPost, path, body, out)
}

// payload 是大多数平台能力接口的请求形状：{appId?, payload:{...}}。
//
// appId 不填：带令牌调用时平台从令牌认出应用，填了反而可能不一致（平台会拒绝
// 与令牌不符的 appId）。
func payload(v any) map[string]any {
	return map[string]any{"payload": v}
}
