package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"clawbench/internal/model"
)

// gatewayTimeout 是单个回调请求的超时。工具的实现要在这段时间里答完；
// 更需要「一次答完」的工具应当在主进程侧做聚合，而不是在 MCP 侧连续请求。
const gatewayTimeout = 30 * time.Second

// ProjectCookieName 是项目作用域 cookie 的名字。
//
// 必须走 model.ScopedCookieName：非默认端口会给 cookie 加前缀
// （如 cb21999_clawbench_project），发裸名会被主进程当成「没有项目」而 403。
// 与 internal/handler/clawbench_command.go 的 clawbenchProjectCookie() 同一口径。
//
// 用函数而不是包级变量：model.ServerPort 要到主进程解析完端口才赋值，
// 同进程内测试也会改它，懒算比启动时算一次更稳。
func ProjectCookieName() string {
	return model.ScopedCookieName("clawbench_project")
}

// Gateway 是 MCP 工具回调主进程 HTTP 接口的客户端。
//
// 凭证（令牌）只存在于这个结构体和出站请求头里：既不写进返回给模型的文本，
// 也不出现在错误信息中，见 sanitizeErr。
type Gateway struct {
	baseURL string
	dataDir string
	project string
	client  *http.Client
}

// NewGateway 创建回调客户端。project 为空时取 os.Getwd()——智能体启动
// MCP 进程时把工作目录设成了当前项目。
func NewGateway(baseURL, dataDir string) *Gateway {
	project, err := os.Getwd()
	if err != nil {
		// 拿不到工作目录只影响项目作用域，不该让整个服务起不来；
		// 后续请求会因为主进程缺少项目 cookie 而明确报错。
		slog.Warn("mcp-server: 无法获取工作目录，项目作用域将为空", "err", err)
		project = ""
	}
	jar, _ := cookiejar.New(nil)
	return &Gateway{
		baseURL: strings.TrimRight(baseURL, "/"),
		dataDir: dataDir,
		project: project,
		client:  &http.Client{Timeout: gatewayTimeout, Jar: jar},
	}
}

// Project 返回当前项目路径。
func (g *Gateway) Project() string { return g.project }

// Get 发送 GET 请求，把 JSON 响应解码到 out（out 可为 nil）。
func (g *Gateway) Get(ctx context.Context, path string, out any) error {
	return g.do(ctx, http.MethodGet, path, nil, out)
}

// Post 发送 POST 请求，body 序列化为 JSON（可为 nil）。
func (g *Gateway) Post(ctx context.Context, path string, body, out any) error {
	return g.do(ctx, http.MethodPost, path, body, out)
}

// Patch 发送 PATCH 请求。
func (g *Gateway) Patch(ctx context.Context, path string, body, out any) error {
	return g.do(ctx, http.MethodPatch, path, body, out)
}

// Delete 发送 DELETE 请求。
func (g *Gateway) Delete(ctx context.Context, path string, out any) error {
	return g.do(ctx, http.MethodDelete, path, nil, out)
}

// do 是所有请求的公共路径。
func (g *Gateway) do(ctx context.Context, method, path string, body, out any) error {
	// 每次请求前重读令牌文件：主进程重启会换令牌，MCP 进程是常驻的，
	// 不重读就得跟着重启。读本地小文件的成本可以忽略。
	token, err := ReadToken(g.dataDir)
	if err != nil {
		return fmt.Errorf("读取 MCP 令牌失败（主进程可能未启动）：%w", err)
	}

	endpoint := g.baseURL + path
	var reqBody io.Reader
	if body != nil {
		encoded, mErr := json.Marshal(body)
		if mErr != nil {
			return fmt.Errorf("序列化请求体失败: %w", mErr)
		}
		reqBody = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, reqBody)
	if err != nil {
		return sanitizeErr(err, token)
	}
	req.Header.Set("X-ClawBench-MCP-Token", token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.project != "" {
		// 与浏览器一致：项目 cookie 的值经过 URL 编码。
		req.AddCookie(&http.Cookie{Name: ProjectCookieName(), Value: url.QueryEscape(g.project)})
	}

	resp, err := g.client.Do(req)
	if err != nil {
		return sanitizeErr(err, token)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return sanitizeErr(err, token)
	}

	// 后端正文同样要脱敏：某个 401 响应体里如果带了凭证，原样交给模型
	// 就等于让模型看见并写进聊天记录（设计里的「必须守住的一条」）。
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.ReplaceAll(businessError(raw), token, "***")
		return &GatewayError{Status: resp.StatusCode, Message: msg}
	}

	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解析主进程响应失败（HTTP %d）: %w", resp.StatusCode, sanitizeErr(err, token))
	}
	return nil
}

// GatewayError 是主进程返回非 2xx 时的错误，只携带状态码与业务错误文本。
type GatewayError struct {
	Status  int
	Message string
}

func (e *GatewayError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("主进程返回 HTTP %d", e.Status)
	}
	return fmt.Sprintf("主进程返回 HTTP %d: %s", e.Status, e.Message)
}

// businessError 从主进程的 JSON 错误体里取业务错误文本。
// 取不到就返回空串；绝不把原始响应体整段交给模型。
func businessError(raw []byte) string {
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	if payload.Error != "" {
		return payload.Error
	}
	return payload.Message
}

// sanitizeErr 把错误文本里的令牌抹掉。凭证永远不能出现在模型能看到的地方，
// 包括错误信息——即便 http 客户端把请求头拼进了错误里也不行。
func sanitizeErr(err error, token string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "***")
	}
	return errors.New(msg)
}
