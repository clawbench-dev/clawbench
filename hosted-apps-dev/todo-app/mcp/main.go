// todo-app 自带的 MCP 服务：把待办暴露成 5 个工具（列出、新建、查看、切换、删除）。
//
// 它由智能体按应用清单启动（stdio），不跟应用页面同一个进程。工具调用走平台
// 的应用代理（/api/apps/todo-app/...），因此：
//   - 待办应用没启动时，代理回 409，这里先调 /start 再重试一次；
//   - 应用没安装时，代理回 404 "app not found"，换成一句人能读懂的话；
//   - 删除仍由平台的确认弹窗拦住（请求带 MCP 令牌，Guard 照常生效）。
//
// 只依赖标准库：应用目录会被拷到数据目录下运行，不能假设模块依赖可用。
package main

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
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	appID = "todo-app"

	//nolint:gosec // G101: 请求头名，不是凭证
	tokenHeader   = "X-ClawBench-MCP-Token"
	projectHeader = "X-ClawBench-Project"

	// tokenFileName 是主进程写在数据目录里的回调凭证（含 base_url）。
	tokenFileName = "mcp-gateway.json" //nolint:gosec // 文件名，不是凭证
	// appBasePath 是经平台应用代理访问待办后端的路径前缀。
	appBasePath = "/api/apps/" + appID
	// cardScope 是清单里卡片提示声明的作用域，与内置命令时期的 cb-todo 一致。
	cardScope = "command:cb-todo"
	// maxTitleRunes 与待办后端一致：超过就截断。
	maxTitleRunes = 200
	// httpTimeout 要覆盖平台确认弹窗的等待（2 分钟），否则用户还在看弹窗，
	// 这里已经超时退出。
	httpTimeout = 3 * time.Minute

	jsonrpcVersion = "2.0"
	keyName        = "name"
	keyDescription = "description"
	keyInputSchema = "inputSchema"
	keyText        = "text"
	keyType        = "type"
)

// tokenFile 是 {数据目录}/mcp-gateway.json 的结构。
type tokenFile struct {
	Token         string `json:"token"`
	BaseURL       string `json:"base_url"`
	ProjectCookie string `json:"project_cookie,omitempty"`
}

// todo 是待办后端返回的精简形状。
type todo struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

func main() {
	if err := run(); err != nil {
		fail(err)
	}
}

// run 是可测试的主体：main 只负责在出错时退出。
func run() error {
	appDir, err := resolveAppDir()
	if err != nil {
		return err
	}
	dataDir := resolveDataDir(appDir)
	tf, err := loadToken(dataDir)
	if err != nil {
		return err
	}
	project, err := projectPath()
	if err != nil {
		return err
	}

	cookieName := tf.ProjectCookie
	if cookieName == "" {
		// 老令牌文件没有这个字段：按端口推算，与主进程同口径。
		cookieName = projectCookieName(tf.BaseURL)
	}
	api := &apiClient{
		baseURL:    strings.TrimRight(tf.BaseURL, "/"),
		token:      tf.Token,
		project:    project,
		cookieName: cookieName,
		client:     newHTTPClient(tf.BaseURL, dataDir),
	}
	srv := &server{api: api, cardPrompt: readCardPrompt(appDir)}
	return srv.serve(os.Stdin, os.Stdout)
}

// projectPath 优先用平台注入的项目路径：后台回合（任务、听记、/btw）没有工作
// 目录，cwd 不可靠；cwd 只作为外部 CLI 启动时的兜底。
func projectPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("CLAWBENCH_PROJECT")); p != "" {
		return p, nil
	}
	project, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("cannot determine the project directory: %w", err)
	}
	return project, nil
}

// exitProcess 让测试可以拦下退出，而不是真的结束测试进程。
var exitProcess = os.Exit

func fail(err error) {
	_, _ = fmt.Fprintln(os.Stderr, "todo-app mcp:", err)
	exitProcess(1)
}

// resolveAppDir 找到应用目录。go run 编译时 runtime.Caller 记录的是源文件
// 的绝对路径（平台把 {{APP_DIR}} 换成了绝对路径），所以从 mcp/main.go 往上
// 两层就是应用目录。
func resolveAppDir() (string, error) {
	// 平台注入的路径最可靠；runtime.Caller 只在手动运行时兜底。
	if dir := strings.TrimSpace(os.Getenv("CLAWBENCH_APP_DIR")); dir != "" {
		return dir, nil
	}
	if _, file, _, ok := runtime.Caller(0); ok && file != "" {
		return filepath.Dir(filepath.Dir(file)), nil
	}
	return "", errors.New("cannot locate the app directory")
}

// resolveDataDir 优先用平台注入的数据目录；手动运行时从应用目录往上两层。
func resolveDataDir(appDir string) string {
	if dir := strings.TrimSpace(os.Getenv("CLAWBENCH_DATA_DIR")); dir != "" {
		return dir
	}
	return filepath.Dir(filepath.Dir(appDir))
}

// loadToken 读取主进程写在 {数据目录}/mcp-gateway.json 的回调凭证。
func loadToken(dataDir string) (tokenFile, error) {
	path := filepath.Join(dataDir, tokenFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return tokenFile{}, fmt.Errorf("cannot read the MCP token at %s (is ClawBench running?): %w", path, err)
	}
	var tf tokenFile
	if err := json.Unmarshal(raw, &tf); err != nil {
		return tokenFile{}, fmt.Errorf("invalid MCP token file %s: %w", path, err)
	}
	if tf.Token == "" || tf.BaseURL == "" {
		return tokenFile{}, fmt.Errorf("MCP token file %s is incomplete", path)
	}
	return tf, nil
}

// projectCookieName 与主进程的 model.ScopedCookieName 同口径：非默认端口
// 会给 cookie 加 cb<port>_ 前缀，发裸名会被当成「没有项目」。
func projectCookieName(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "clawbench_project"
	}
	port := u.Port()
	if port == "" || port == "20000" {
		return "clawbench_project"
	}
	return "cb" + port + "_clawbench_project"
}

// newHTTPClient 构造回调平台的 HTTP 客户端。
//
// 主进程用 HTTPS 时，base_url 是 https://127.0.0.1:<port>，证书上写的却是域名；
// 默认校验会报「证书有效但不匹配 127.0.0.1」。这里信任主进程自己的证书，并把
// TLS 校验用的名字换成证书声明的域名——连接仍然只走回环，不关校验。
func newHTTPClient(baseURL, dataDir string) *http.Client {
	if !strings.HasPrefix(strings.ToLower(baseURL), "https://") {
		return &http.Client{Timeout: httpTimeout}
	}
	certs := loadCertificates(resolveCertDir(dataDir))
	if len(certs) == 0 {
		return &http.Client{Timeout: httpTimeout}
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	for _, c := range certs {
		pool.AddCert(c)
	}
	cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	if name := serverNameFor(baseURL, certs); name != "" {
		cfg.ServerName = name
	}
	return &http.Client{Timeout: httpTimeout, Transport: &http.Transport{TLSClientConfig: cfg}}
}

// resolveCertDir 与主进程同一口径：config.yaml 的 tls.cert_dir 优先，否则
// 默认 {数据目录}/config/tls。这里只做一行文本扫描，不引入 YAML 依赖。
func resolveCertDir(dataDir string) string {
	path := filepath.Join(dataDir, "config", "config.yaml")
	if raw, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
			if ok && strings.TrimSpace(key) == "cert_dir" {
				if dir := strings.Trim(strings.TrimSpace(value), `"'`); dir != "" {
					return dir
				}
			}
		}
	}
	return filepath.Join(dataDir, "config", "tls")
}

// loadCertificates 读出目录下所有 *.pem 里的 CERTIFICATE 块。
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

// serverNameFor 只在证书不覆盖 base_url 的地址时，返回证书里的第一个非通配域名。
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
	for _, c := range certs {
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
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
	for _, c := range certs {
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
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

// apiClient 调用平台的应用代理。
type apiClient struct {
	baseURL    string
	token      string
	project    string
	cookieName string
	client     *http.Client
}

// httpError 是平台返回非 2xx 时的错误，带状态码供 409 重试判断。
type httpError struct {
	status  int
	message string
}

func (e *httpError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("platform returned HTTP %d", e.status)
	}
	return fmt.Sprintf("platform returned HTTP %d: %s", e.status, e.message)
}

// ensureStarted 确保应用已经启动。启动接口是幂等的，已经在跑时直接返回。
func (c *apiClient) ensureStarted(ctx context.Context) error {
	return c.once(ctx, http.MethodPost, appBasePath+"/start", nil, nil)
}

// do 在 409（应用没在运行）时先启动应用，再重试一次。
//
// 只重试一次是刻意的：启动之后仍然 409，说明应用真的起不来，继续重试只会把
// 一次明确的失败拖成几十秒的等待。
func (c *apiClient) do(ctx context.Context, method, path string, body, out any) error {
	err := c.once(ctx, method, path, body, out)
	var he *httpError
	// 只有「应用没在运行」的 409 才值得拉起重试。确认弹窗被拒/超时也回 409，
	// 那种情况重试只会再弹一次，必须原样把原因交给模型。
	if !errors.As(err, &he) || he.status != http.StatusConflict || he.message != "app is not running" {
		return err
	}
	if startErr := c.once(ctx, http.MethodPost, appBasePath+"/start", nil, nil); startErr != nil {
		return fmt.Errorf("待办应用没有运行，尝试启动也失败了：%w", startErr)
	}
	if retryErr := c.once(ctx, method, path, body, out); retryErr != nil {
		return fmt.Errorf("待办应用启动后仍无法访问：%w", retryErr)
	}
	return nil
}

func (c *apiClient) once(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set(tokenHeader, c.token)
	req.Header.Set(projectHeader, c.project)
	req.AddCookie(&http.Cookie{Name: c.cookieName, Value: url.QueryEscape(c.project)})
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &httpError{status: resp.StatusCode, message: businessMessage(raw)}
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("cannot parse the app reply: %w", err)
	}
	return nil
}

// businessMessage 从平台/应用的 JSON 错误体里取一句人话。
func businessMessage(raw []byte) string {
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

// friendly 把应用相关的 404 换成模型能直接转述的话。
func friendly(err error) error {
	var he *httpError
	if !errors.As(err, &he) || he.status != http.StatusNotFound {
		return err
	}
	if he.message == "app not found" {
		return errors.New("待办应用未安装：请在应用中心安装「待办」后再试")
	}
	return errors.New("待办不存在（id 可能不对），先用 list_todos 确认")
}

// readCardPrompt 取清单里给 cb-todo 作用域声明的卡片提示。
//
// 与主进程 cardkit 同一来源（应用自己的 manifest.json），新建待办后原样交给
// 模型，前端才能把提示里的 cb-card 围栏块渲染成卡片。清单现在用 cards 数组；
// 旧的单张 card 写法仍然读，避免样例回退时静默失效。
func readCardPrompt(appDir string) string {
	raw, err := os.ReadFile(filepath.Join(appDir, "manifest.json"))
	if err != nil {
		return ""
	}
	type cardDecl struct {
		Prompt      string `json:"prompt"`
		PromptScope string `json:"promptScope"`
	}
	var m struct {
		Card  *cardDecl  `json:"card"`
		Cards []cardDecl `json:"cards"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	if m.Card != nil && m.Card.PromptScope == cardScope {
		return strings.TrimSpace(m.Card.Prompt)
	}
	for _, c := range m.Cards {
		if c.PromptScope == cardScope {
			return strings.TrimSpace(c.Prompt)
		}
	}
	return ""
}

// ── MCP stdio 协议 ────────────────────────────────────────────────
//
// 只实现智能体用到的几个方法：initialize、ping、tools/list、tools/call。
// 消息是换行分隔的 JSON-RPC，stdin 一行一条、stdout 一行一条。

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type server struct {
	api        *apiClient
	cardPrompt string
}

func (s *server) serve(in io.Reader, out io.Writer) error {
	dec := json.NewDecoder(in)
	enc := json.NewEncoder(out)
	for {
		var req rpcRequest
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		// 没有 id 的是通知（如 notifications/initialized），不需要回复。
		if len(req.ID) == 0 {
			continue
		}
		if err := enc.Encode(s.handle(req)); err != nil {
			return err
		}
	}
}

func (s *server) handle(req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{JSONRPC: jsonrpcVersion, ID: req.ID, Result: s.initializeResult(req.Params)}
	case "ping":
		return rpcResponse{JSONRPC: jsonrpcVersion, ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{JSONRPC: jsonrpcVersion, ID: req.ID, Result: map[string]any{"tools": toolDefs()}}
	case "tools/call":
		return s.callTool(req.ID, req.Params)
	default:
		return rpcResponse{JSONRPC: jsonrpcVersion, ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method}}
	}
}

func (s *server) initializeResult(params json.RawMessage) map[string]any {
	// 回显客户端请求的版本：不同客户端版本差在能力协商上，回一个固定旧版本
	// 会让新客户端降级。
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := p.ProtocolVersion
	if version == "" {
		version = "2025-06-18"
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{keyName: appID, "version": "1"},
	}
}

func (s *server) callTool(id json.RawMessage, params json.RawMessage) rpcResponse {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return toolError(id, "invalid tools/call arguments: "+err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
	defer cancel()

	switch p.Name {
	case "list_todos":
		return s.listTodos(ctx, id)
	case "create_todo":
		return s.createTodo(ctx, id, p.Arguments)
	case "get_todo":
		return s.getTodo(ctx, id, p.Arguments)
	case "toggle_todo":
		return s.toggleTodo(ctx, id, p.Arguments)
	case "delete_todo":
		return s.deleteTodo(ctx, id, p.Arguments)
	default:
		return toolError(id, "unknown tool: "+p.Name)
	}
}

func (s *server) listTodos(ctx context.Context, id json.RawMessage) rpcResponse {
	var resp struct {
		Todos []todo `json:"todos"`
	}
	if err := s.api.do(ctx, http.MethodGet, appBasePath+"/api/todos", nil, &resp); err != nil {
		return toolError(id, friendly(err).Error())
	}
	if resp.Todos == nil {
		resp.Todos = []todo{}
	}
	out := map[string]any{"todos": resp.Todos}
	// The progress card carries its numbers in the block's data, so the tool
	// can hand the model an exact card block instead of asking it to count.
	done := 0
	for _, t := range resp.Todos {
		if t.Done {
			done++
		}
	}
	out["card_prompt"] = "如果用户在问进度或完成情况，输出：" + cardBlock("todo-stats", map[string]any{
		"total": len(resp.Todos),
		"done":  done,
	})
	return toolJSON(id, out)
}

// cardBlock renders a cb-card fenced block: the shape the platform reads as a
// card. The payload is built with json.Marshal, so the JSON is valid whatever
// the numbers are.
func cardBlock(card string, data map[string]any) string {
	raw, _ := json.Marshal(map[string]any{"card": card, "data": data})
	return "```cb-card\n" + string(raw) + "\n```"
}

func (s *server) createTodo(ctx context.Context, id json.RawMessage, args json.RawMessage) rpcResponse {
	var in struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return toolError(id, "invalid arguments: "+err.Error())
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return toolError(id, "title 不能为空")
	}
	if runes := []rune(title); len(runes) > maxTitleRunes {
		title = string(runes[:maxTitleRunes])
	}
	var created todo
	if err := s.api.do(ctx, http.MethodPost, appBasePath+"/api/todos", map[string]any{"title": title}, &created); err != nil {
		return toolError(id, friendly(err).Error())
	}
	out := map[string]any{"todo": created}
	if s.cardPrompt != "" {
		out["card_prompt"] = s.cardPrompt
	}
	return toolJSON(id, out)
}

func (s *server) getTodo(ctx context.Context, id json.RawMessage, args json.RawMessage) rpcResponse {
	todoID, err := parseID(args)
	if err != nil {
		return toolError(id, err.Error())
	}
	var t todo
	if err := s.api.do(ctx, http.MethodGet, todoPath(todoID), nil, &t); err != nil {
		return toolError(id, friendly(err).Error())
	}
	return toolJSON(id, t)
}

func (s *server) toggleTodo(ctx context.Context, id json.RawMessage, args json.RawMessage) rpcResponse {
	todoID, err := parseID(args)
	if err != nil {
		return toolError(id, err.Error())
	}
	var t todo
	if err := s.api.do(ctx, http.MethodPost, todoPath(todoID)+"/toggle", nil, &t); err != nil {
		return toolError(id, friendly(err).Error())
	}
	return toolJSON(id, t)
}

func (s *server) deleteTodo(ctx context.Context, id json.RawMessage, args json.RawMessage) rpcResponse {
	todoID, err := parseID(args)
	if err != nil {
		return toolError(id, err.Error())
	}
	// 先确保应用在跑，再发删除。删除要弹确认；如果先发删除、等应用 409 再重试，
	// 重试是一次新请求，用户会被问两遍。
	if err := s.api.ensureStarted(ctx); err != nil {
		return toolError(id, friendly(err).Error())
	}
	if err := s.api.once(ctx, http.MethodDelete, todoPath(todoID), nil, nil); err != nil {
		return toolError(id, friendly(err).Error())
	}
	return toolJSON(id, map[string]any{"ok": true})
}

func parseID(args json.RawMessage) (int64, error) {
	var in struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return 0, fmt.Errorf("invalid arguments: %w", err)
	}
	if in.ID <= 0 {
		return 0, errors.New("id 必须是正整数；先用 list_todos 取得正确 id")
	}
	return in.ID, nil
}

func todoPath(id int64) string {
	return fmt.Sprintf("%s/api/todos/%d", appBasePath, id)
}

func toolJSON(id json.RawMessage, value any) rpcResponse {
	raw, err := json.Marshal(value)
	if err != nil {
		return toolError(id, err.Error())
	}
	return rpcResponse{JSONRPC: jsonrpcVersion, ID: id, Result: map[string]any{
		"content": []any{map[string]any{keyType: keyText, keyText: string(raw)}},
	}}
}

func toolError(id json.RawMessage, message string) rpcResponse {
	return rpcResponse{JSONRPC: jsonrpcVersion, ID: id, Result: map[string]any{
		"content": []any{map[string]any{keyType: keyText, keyText: message}},
		"isError": true,
	}}
}

// toolDefs 是给模型的工具清单。描述与旧的内置工具保持一致，避免行为变化。
func toolDefs() []any {
	idSchema := map[string]any{
		keyType: "object",
		"properties": map[string]any{
			"id": map[string]any{keyType: "integer", keyDescription: "待办 id"},
		},
		"required":             []string{"id"},
		"additionalProperties": false,
	}
	return []any{
		map[string]any{
			keyName:        "list_todos",
			keyDescription: "列出待办应用里的全部待办（按创建时间倒序），返回 id、标题、是否完成。",
			keyInputSchema: map[string]any{keyType: "object", "properties": map[string]any{}, "additionalProperties": false},
		},
		map[string]any{
			keyName: "create_todo",
			keyDescription: "新建一条待办。若返回值带 card_prompt，必须照它把卡片标签原样输出到回复里（前端靠它渲染卡片）。" +
				"id 只能用返回值，不能自己编。",
			keyInputSchema: map[string]any{
				keyType: "object",
				"properties": map[string]any{
					"title": map[string]any{keyType: "string", keyDescription: "待办标题（必填，最多 200 字，用用户的语言）"},
				},
				"required":             []string{"title"},
				"additionalProperties": false,
			},
		},
		map[string]any{
			keyName:        "get_todo",
			keyDescription: "查看一条待办（id、标题、是否完成）。id 不存在时返回 404，用 list_todos 拿正确 id。",
			keyInputSchema: idSchema,
		},
		map[string]any{
			keyName:        "toggle_todo",
			keyDescription: "切换一条待办的完成状态（是切换而非设置，先确认当前状态）。",
			keyInputSchema: idSchema,
		},
		map[string]any{
			keyName: "delete_todo",
			keyDescription: "删除一条待办，不可恢复；只是标记完成请用 toggle_todo。" +
				"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
			keyInputSchema: idSchema,
		},
	}
}
