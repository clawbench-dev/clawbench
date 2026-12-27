package mcpserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// gatewayTimeout 是单个回调请求的超时。工具的实现要在这段时间里答完；
// 更需要「一次答完」的工具应当在主进程侧做聚合，而不是在 MCP 侧连续请求。
//
// 必须大于主进程的确认等待（confirm.Timeout = 2 分钟）与凭证申请等待
// （secretrequest.Timeout = 2 分钟），否则客户端先超时会取消请求上下文，
// 卡片随之消失、模型收到超时——用户看到的是「刚要点就没了」。
// 凭证工具允许最长 5 分钟（secret_http / secret_run 的 300 秒上限），这里
// 留 1 分钟余量，避免工具自身没超时、通道先把请求掐断。
const gatewayTimeout = 6 * time.Minute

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
	// agentID 是「这个 MCP 子进程是给哪个专家用的」。空值表示没有身份：
	// 回调主进程时不发身份头，主进程按「不是任何专家」处理（只按项目归属
	// 校验，与浏览器请求同一语义）。
	agentID string
	// sessionID 是「这个 MCP 子进程是给哪个会话用的」（启动参数 --session-id）。
	// 外部 CLI 每个会话一个 ACP 连接，启动的内置服务进程因此只认这一个会话；
	// 内置专家的会话走每次调用的工具参数，入口里优先取它。
	sessionID string
	client    *http.Client
}

// NewGateway 创建回调客户端。project 为空时取 os.Getwd()——专家启动
// MCP 进程时把工作目录设成了当前项目。
func NewGateway(baseURL, dataDir, agentID, sessionID string) *Gateway {
	project, err := os.Getwd()
	if err != nil {
		// 拿不到工作目录只影响项目作用域，不该让整个服务起不来；
		// 后续请求会因为主进程缺少项目 cookie 而明确报错。
		slog.Warn("mcp-server: 无法获取工作目录，项目作用域将为空", "err", err)
		project = ""
	}
	jar, _ := cookiejar.New(nil)
	return &Gateway{
		baseURL:   strings.TrimRight(baseURL, "/"),
		dataDir:   dataDir,
		project:   project,
		agentID:   agentID,
		sessionID: sessionID,
		client:    &http.Client{Timeout: gatewayTimeout, Jar: jar, Transport: newGatewayTransport(baseURL, dataDir)},
	}
}

// newGatewayTransport 构造回调用的 HTTP 传输。
//
// 主进程用 HTTPS 时，base_url 是 https://127.0.0.1:<port>（回环地址，不经外网）。
// 证书上写的是域名（例如 xulongzhe.top），于是链能验过、名字对不上，报
// x509: certificate is valid for xulongzhe.top, not 127.0.0.1。
//
// 处理办法：**连接仍然打到 127.0.0.1**，只是把 TLS 校验用的 ServerName
// 换成这张证书自己声明的域名。这样既不绕外网、也不关校验（**绝不**用
// InsecureSkipVerify：那等于对任何自签证书放行，中间人可乘）。
//
// http 时返回默认传输（不需要额外信任）。
func newGatewayTransport(baseURL, dataDir string) http.RoundTripper {
	if !strings.HasPrefix(strings.ToLower(baseURL), "https://") {
		return http.DefaultTransport
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	// 与主进程/--gen-cert 用同一套目录解析：先看 config.yaml 的 tls.cert_dir，
	// 再看默认的 {DataDir}/config/tls。子进程不加载完整配置，只读这一段。
	dir := resolveCertDir(dataDir)
	certs := loadCertificates(dir)
	if len(certs) == 0 {
		slog.Warn("mcp-server: HTTPS 已启用但没找到可信任的证书文件，回调可能失败", "dir", dir)
	}
	for _, c := range certs {
		pool.AddCert(c)
	}
	cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	if name := serverNameFor(baseURL, certs); name != "" {
		cfg.ServerName = name
	}
	return &http.Transport{TLSClientConfig: cfg}
}

// serverNameFor 决定 TLS 校验该用哪个名字。
//
// 只在「base_url 的地址不被证书覆盖、但证书里有可用的域名」时才返回名字：
//   - base_url 已经是域名且证书里有它 → 返回空，按默认行为校验；
//   - base_url 是 IP 且证书的 IP 白名单里有它（--gen-cert 生成的自签证书
//     就是这样）→ 返回空，同样不用改；
//   - 否则取证书里第一个非通配的 DNS 名，交给 tls.Config.ServerName。
//
// 通配符（*.example.com）不能直接当 ServerName 用，所以跳过；找不到就返回空，
// 让校验按原样失败，而不是悄悄放行。
func serverNameFor(baseURL string, certs []*x509.Certificate) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if host == "" {
		return ""
	}
	now := time.Now()

	// 证书已经覆盖这个地址（IP 或域名），不需要改名字。
	for _, c := range certs {
		if !certUsable(c, now) {
			continue
		}
		if ip := net.ParseIP(host); ip != nil {
			for _, certIP := range c.IPAddresses {
				if certIP.Equal(ip) {
					return ""
				}
			}
			continue
		}
		if err := c.VerifyHostname(host); err == nil {
			return ""
		}
	}

	// 没覆盖：取一个能当 ServerName 用的域名（优先非通配）。
	for _, c := range certs {
		if !certUsable(c, now) {
			continue
		}
		for _, name := range c.DNSNames {
			if !strings.HasPrefix(name, "*.") {
				return name
			}
		}
	}
	return ""
}

// certUsable 判断证书当前是否在有效期内。
func certUsable(c *x509.Certificate, now time.Time) bool {
	return !now.Before(c.NotBefore) && !now.After(c.NotAfter)
}

// loadCertificates 读出目录下所有 *.pem 里的 CERTIFICATE 块。
// 私钥/非证书 PEM 块会被跳过；解析失败的文件整份忽略。
func loadCertificates(dir string) []*x509.Certificate {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []*x509.Certificate
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pem") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for {
			var block *pem.Block
			block, data = pem.Decode(data)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" {
				continue
			}
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				continue
			}
			out = append(out, c)
		}
	}
	return out
}

// resolveCertDir 与 cmd/server 的 certDirForCLI 同一逻辑：config.yaml 的
// tls.cert_dir 优先，否则默认 {DataDir}/config/tls。只解析 tls 段。
func resolveCertDir(dataDir string) string {
	path := platform.FindConfigPath(dataDir)
	if data, err := os.ReadFile(path); err == nil {
		var cfg struct {
			TLS struct {
				CertDir string `yaml:"cert_dir"`
			} `yaml:"tls"`
		}
		if yaml.Unmarshal(data, &cfg) == nil && strings.TrimSpace(cfg.TLS.CertDir) != "" {
			return cfg.TLS.CertDir
		}
	}
	return filepath.Join(dataDir, "config", "tls")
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

// Put 发送 PUT 请求。
func (g *Gateway) Put(ctx context.Context, path string, body, out any) error {
	return g.do(ctx, http.MethodPut, path, body, out)
}

// Delete 发送 DELETE 请求。
func (g *Gateway) Delete(ctx context.Context, path string, out any) error {
	return g.do(ctx, http.MethodDelete, path, nil, out)
}

// do 是所有请求的公共路径。
func (g *Gateway) do(ctx context.Context, method, path string, body, out any) error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	// 每次请求前重读令牌文件：主进程重启会换令牌，MCP 进程是常驻的，
	// 不重读就得跟着重启。读本地小文件的成本可以忽略。
	tf, err := ReadTokenFile(g.dataDir)
	if err != nil {
		return fmt.Errorf("读取 MCP 令牌失败（主进程可能未启动）：%w", err)
	}
	token := tf.Token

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
	// 身份头：主进程按它判断「这个专家能访问哪些知识库」。
	//
	// 空值不发——老配置、第三方服务没写 {{AGENT_ID}} 占位符都属于这种。主
	// 进程收到不带身份头的请求时只按项目归属校验，与浏览器请求同一语义。
	if g.agentID != "" {
		req.Header.Set(middleware.AgentIDHeader, g.agentID)
	}
	// 会话头：主进程的需确认卡靠它把卡片放进正确的会话。每次调用的工具参数
	// （内置专家注入的 clawbench_session_id）优先——同一个进程池可能被多个
	// 会话轮流使用；没有时用启动参数里的会话（外部 CLI 一个会话一个进程）。
	// 两者都没有就不发，主进程按「归不到会话」处理（拒绝并说明，不静默放行）。
	sessionID := callerFromContext(ctx).sessionID
	if sessionID == "" {
		sessionID = g.sessionID
	}
	if sessionID != "" {
		req.Header.Set(middleware.SessionIDHeader, sessionID)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.project != "" {
		// 与浏览器一致：项目 cookie 的值经过 URL 编码。
		//
		// 名字取令牌文件里记下的那个：主进程跑在非默认端口时 cookie 名带
		// cb<port>_ 前缀，而 MCP 子进程只拿到 --data-dir、并不知道端口，
		// 自己按 ProjectCookieName() 推算会推成裸名，主进程读不到项目就
		// 一律 403 NoProjectSelected。令牌文件没有这个字段时才退回推算。
		name := tf.ProjectCookie
		if name == "" {
			name = ProjectCookieName()
		}
		req.AddCookie(&http.Cookie{Name: name, Value: url.QueryEscape(g.project)})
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
//
// 有 details 清单时（工作流校验失败这类「一句话 + 逐条问题」的响应）把每条
// 问题的 message 拼在后面：只回一句 "graph validation failed" 模型没法定位，
// 只能再调一次 check 或靠猜。
func businessError(raw []byte) string {
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Details []struct {
			Message string `json:"message"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	base := payload.Error
	if base == "" {
		base = payload.Message
	}
	var parts []string
	for _, d := range payload.Details {
		if msg := strings.TrimSpace(d.Message); msg != "" {
			parts = append(parts, msg)
		}
	}
	if len(parts) == 0 {
		return base
	}
	if base == "" {
		return strings.Join(parts, "；")
	}
	return base + "：" + strings.Join(parts, "；")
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
