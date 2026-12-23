//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/appagents"
	"clawbench/internal/apphost"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugin/workflow"
	"clawbench/internal/service"
	"clawbench/internal/skill"
)

// appHost 是全局的应用托管器。由 cmd/server 在启动时装配，未装配时应用相关
// 路由一律 503——与"功能没开"的处理方式一致，不假装可用。
var appHost *AppHostRuntime

// AppHostRuntime 把托管一个应用所需的三样东西捆在一起：清单与运行态、起停、
// 令牌签发。HTTP 层只跟它打交道。
type AppHostRuntime struct {
	Supervisor *apphost.Supervisor
	Registry   *apphost.Registry
	Tokens     *apphost.Tokens
}

// SetAppHost 装配应用托管。传 nil 表示关掉这条功能。
func SetAppHost(rt *AppHostRuntime) {
	appHost = rt
	if rt == nil {
		model.RegisterAppMCPServers(nil)
		skill.RegisterAppAgentScope(nil)
		return
	}
	// 应用声明的 MCP 服务不写进配置文件：应用目录是唯一来源，装/卸自动生效。
	model.RegisterAppMCPServers(rt.appMCPServers)
	// 技能过滤要知道「这个应用有没有声明 agents」：声明了，它的技能只给这些
	// 专家；没声明，保持对所有专家可用。
	skill.RegisterAppAgentScope(rt.appHasAgents)
}

// appHasAgents reports whether the installed app declares its own agents.
func (rt *AppHostRuntime) appHasAgents(appID string) bool {
	if rt == nil || rt.Registry == nil {
		return false
	}
	m, ok := rt.Registry.Get(appID)
	return ok && len(m.Agents) > 0
}

// appDirArgPlaceholder 是应用 MCP 参数里的「应用目录」占位。
//
// 应用带来的 stdio MCP 进程由专家启动，工作目录是**项目**而不是应用目录；
// 需要跑应用目录里的脚本时（如 go run {{APP_DIR}}/mcp/main.go），必须把
// 绝对路径写进参数。平台在这里替换，应用清单不必知道数据目录在哪。
const appDirArgPlaceholder = "{{APP_DIR}}"

// 应用 MCP 进程由专家启动，拿不到主进程的变量。平台在注入服务时把这两个
// 路径写进 env：应用目录用于定位自己的文件，数据目录用于读 mcp-gateway.json。
const (
	appMCPAppDirEnv  = "CLAWBENCH_APP_DIR"
	appMCPDataDirEnv = "CLAWBENCH_DATA_DIR"
)

// appMCPServers 把已安装应用声明的 MCP 服务转成平台的服务形状。
//
// stdio 的相对命令按应用目录解析：应用把可执行文件放在自己目录里是最自然的
// 写法，而 MCP 的 command 是要交给 exec 的路径。解析不到就原样返回，让启动
// 失败时报出那个名字，而不是悄悄换成别的东西。
//
// 参数里的 {{APP_DIR}} 同样按应用目录替换：MCP 进程的工作目录是项目，直接写
// 相对路径会找不到应用自己的文件。
func (rt *AppHostRuntime) appMCPServers() []model.MCPServer {
	if rt == nil || rt.Registry == nil {
		return nil
	}
	var out []model.MCPServer
	for _, m := range rt.Registry.List() {
		appDir := rt.Registry.Dir(m.ID)
		for _, s := range m.MCP {
			cmd := s.Command
			if s.Transport == "stdio" && cmd != "" && !filepath.IsAbs(cmd) {
				candidate := filepath.Join(appDir, cmd)
				if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
					cmd = candidate
				}
			}
			args := make([]string, len(s.Args))
			for i, a := range s.Args {
				args[i] = strings.ReplaceAll(a, appDirArgPlaceholder, appDir)
			}
			env := make(map[string]string, len(s.Env)+2)
			for k, v := range s.Env {
				env[k] = v
			}
			env[appMCPAppDirEnv] = appDir
			if model.DataDir != "" {
				env[appMCPDataDirEnv] = model.DataDir
			}
			out = append(out, model.MCPServer{
				Name:      s.Name,
				Transport: s.Transport,
				Command:   cmd,
				Args:      args,
				Env:       env,
				URL:       s.URL,
				Headers:   s.Headers,
				AppID:     m.ID,
				AppScoped: len(m.Agents) > 0,
			})
		}
	}
	return out
}

// AppHost 返回当前装配的托管器，供 cmd/server 做关闭时清理。
func AppHost() *AppHostRuntime { return appHost }

// appCapabilityHeader 是应用进程回调平台接口时携带的令牌头。
const appCapabilityHeader = "X-ClawBench-App-Token"

// appIDHeader 是平台转发给应用的"你被谁调用"的头。
const appIDHeader = "X-ClawBench-App-ID"

// appPlatformHeader 告诉应用平台在哪。
//
// 应用只知道自己的端口，写死平台地址会在换端口时静默失效（症状是"应用能起来
// 但一调平台就超时"）。所以由转发注入，应用照读。
const appPlatformHeader = "X-ClawBench-Platform"

// appProjectHeader 是当前请求所属项目的路径。
//
// 应用不该自己去猜用户打开了哪个项目：那个决定属于平台（cookie），不属于应用。
const appProjectHeader = "X-ClawBench-Project"

// appPrefixPath 是应用相关路由的共同前缀，也是 appIDFromPath 的解析起点。
const appPrefixPath = "/api/apps/"

// requireAppHost 在托管未装配时写 503 并返回 false。
func requireAppHost(w http.ResponseWriter) bool {
	if appHost == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			strReqError: "app hosting is not enabled",
		})
		return false
	}
	return true
}

// appEntry 是列表里的一项。
type appEntry struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Kind        apphost.Kind `json:"kind"`
	// Version 是应用自己的版本号。前端拿它给欢迎模块的地址加版本参数，
	// 升级后不会继续用浏览器里缓存的旧模块。
	Version      string          `json:"version,omitempty"`
	Runtime      apphost.Runtime `json:"runtime"`
	Capabilities []string        `json:"capabilities,omitempty"`
	// Icon 是应用自定义图标的 data URL；没配就是空串，前端退回默认图标。
	Icon   string `json:"icon,omitempty"`
	Broken string `json:"broken,omitempty"`
	// Hidden marks a card-only app: it belongs to the chat, not the dock. It is
	// still listed here so the management panel can show and delete it.
	Hidden bool `json:"hidden,omitempty"`
	// MCP 是这个应用带的 MCP 服务摘要。设置页的 MCP 列表用它展示"哪些服务
	// 来自哪个应用"——这些服务不写进 config.yaml，只靠这里能看到。
	//
	// 只给名字和传输方式：command/url/env 可能带凭证，设置页不需要，也不该
	// 把它们送到前端。
	MCP []appMCPEntry `json:"mcp,omitempty"`
	// Agents 是这个应用提供的专家摘要。应用中心用它显示「提供 N 个专家」。
	Agents []appagents.Summary `json:"agents,omitempty"`
	// Workflows 是这个应用提供的工作流摘要（只读，装完出现在流程列表里）。
	Workflows []workflow.AppWorkflowSummary `json:"workflows,omitempty"`
	// AgentTools 是这些专家请求的工具权限并集（fs.read / fs.write / exec），
	// 让用户在装之前就能看到这个应用要什么。
	AgentTools []string `json:"agentTools,omitempty"`
}

// appMCPEntry 是应用 MCP 服务在列表里的摘要。
type appMCPEntry struct {
	Name      string `json:"name"`
	Transport string `json:"transport"`
}

// ServeAppsList 列出全部应用（可用 + 坏的）。
//
// 坏的应用也列出来：用户最需要知道的是"我装了一个但它坏了、坏在哪"，
// 而不是它从列表里静静消失。
func ServeAppsList(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	// 每次列表都重新扫一遍盘：装应用就是把目录放进去，不该要求用户重启服务
	// 才能看见。扫盘只读 manifest（数量是个位数到几十），比"改了目录却不知道
	// 为什么没生效"便宜得多。坏清单不会让整次扫描失败，它照旧进 broken 列表。
	_ = appHost.Registry.Reload()
	// 清单变了（装、删、手动改、坏掉）就对一次账。Sync 只写应用拥有的列，
	// 幂等；失败只记日志，不能让应用列表整个 500——用户要先能看见应用本身。
	if err := appagents.Sync(appHost.Registry); err != nil {
		slog.Warn("app agents sync failed", "error", err)
	}
	if err := workflow.SyncApps(appHost.Registry); err != nil {
		slog.Warn("app workflows sync failed", "error", err)
	}

	list := appHost.Registry.List()
	entries := make([]appEntry, 0, len(list))
	for _, m := range list {
		var mcp []appMCPEntry
		for _, s := range m.MCP {
			mcp = append(mcp, appMCPEntry{Name: s.Name, Transport: s.Transport})
		}
		entries = append(entries, appEntry{
			ID:           m.ID,
			Name:         m.Name,
			Description:  m.Description,
			Kind:         m.Kind,
			Version:      m.Version,
			Runtime:      appHost.Supervisor.Runtime(m.ID),
			Capabilities: m.Capabilities,
			Icon:         appHost.Registry.IconDataURL(m.ID),
			Hidden:       m.Hidden,
			MCP:          mcp,
			Agents:       appagents.SummariesFor(m),
			Workflows:    workflow.SummariesFor(m),
			AgentTools:   appAgentTools(m),
		})
	}

	// 坏的排后面，用 Broken 字段带上原因。
	broken := appHost.Registry.Broken()
	for id, err := range broken {
		entries = append(entries, appEntry{
			ID:     id,
			Name:   id,
			Kind:   "",
			Broken: err.Error(),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"apps": entries,
		// appsDir 是应用目录本身。设置里"怎么安装"那一段要把这个路径显示给用户
		// （手动放目录是最后一条路，也是最不需要信任任何上传逻辑的那条）。列表
		// 本来就只有登录用户拿得到，而字体设置已经在返回服务器目录了。
		"appsDir": appHost.Registry.Root(),
	})
}

// appAgentTools returns the union of the tool grants the app's agents request.
// It is a display summary only: the actual grant lives on each agent row and is
// still filtered by the backend (external CLIs ignore it).
func appAgentTools(m *apphost.Manifest) []string {
	seen := map[string]bool{}
	for _, a := range m.Agents {
		if a.Tools == nil {
			continue
		}
		if a.Tools.Exec {
			seen[model.CapExec] = true
		}
		if a.Tools.Write {
			seen[model.CapFSWrite] = true
		}
		if a.Tools.Read {
			seen[model.CapFSRead] = true
		}
	}
	out := make([]string, 0, len(seen))
	for _, c := range []string{model.CapFSRead, model.CapFSWrite, model.CapExec} {
		if seen[c] {
			out = append(out, c)
		}
	}
	return out
}

// ServeAppStart 启动一个应用（幂等）。
func ServeAppStart(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	id := appIDFromPath(r, "/start")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	rt, err := appHost.Supervisor.Start(r.Context(), id)
	if err != nil {
		// 三种错误要对得上三种原因：应用不存在是 404，纯前端没有进程可起是
		// 400（请求本身不成立），其余（分配不到端口、日志打不开、进程起不来）
		// 是服务端故障，报 500。一律 400 会让用户以为是自己写错了请求。
		switch {
		case errors.Is(err, apphost.ErrAppNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{strReqError: err.Error()})
		case errors.Is(err, apphost.ErrNoProcess):
			writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeJSON(w, http.StatusRequestTimeout, map[string]string{strReqError: err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, rt)
}

// ServeAppStop 停止一个应用（幂等）。
func ServeAppStop(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	id := appIDFromPath(r, "/stop")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	rt, err := appHost.Supervisor.Stop(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rt)
}

// ServeAppStatus 返回一个应用的运行态。
func ServeAppStatus(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id := appIDFromPath(r, "/status")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	if _, ok := appHost.Registry.Get(id); !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errAppNotFound})
		return
	}
	writeJSON(w, http.StatusOK, appHost.Supervisor.Runtime(id))
}

// ServeAppUI 把应用的页面发出去——带不带后台都一样。
//
// 路径形态：/api/apps/<id>/ui/<相对路径>。只允许读应用目录里的文件，越界一律拒。
func ServeAppUI(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/apps/")
	slash := strings.Index(rest, "/ui/")
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	id := rest[:slash]
	m, ok := appHost.Registry.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rel := rest[slash+len("/ui/"):]
	if rel == "" {
		rel = m.EntryFile()
	}
	// 页面一律由平台从应用目录发出，**有没有后端都一样**。
	//
	// 过去带后台的应用在这里只能取 .js（卡片模块），页面必须由它自己的进程发。
	// 那条限制让"页面从哪来"变成了一个随形态变化的问题，作者于是必须知道
	// 自己是哪种。现在进程只提供接口（/api/...），页面统一走这里。
	//
	// 代价是"让后端动态生成 HTML"这条路没有了；静态页与 SPA 不受影响。
	appDir := appHost.Registry.Dir(id)
	// 符号链接也要挡：应用目录是外来的数据，里面放一个指向 /etc 的链接，
	// 词法上完全合法的路径也能把外面的文件发出去。
	full, err := apphost.ResolveExistingPath(appDir, rel)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{strReqError: "path escapes the app directory"})
		return
	}

	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}

	// 页面由平台发出，不给它任何长期凭证：登录态在 cookie 里，页面拿到的只是
	// 平台按用户身份代发的结果。`nosniff` 防止按内容猜类型执行。
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filepath.Base(full), st.ModTime(), f)
}

// ServeAppProxy 把 /api/apps/<id>/... 转发到该应用的端口。
//
// 三条要紧的：
//   - 必须经过登录鉴权（在 RegisterRoutes 里套 middleware.Auth）。
//   - **不把用户的 session cookie 转给应用**：cookie 留在平台侧，这是把
//     登录态与应用隔开的关键。应用拿到的是平台替它用的作用域令牌。
//   - 应用还没在跑时返回 409，而不是替它自动起：启动是显式动作，让人能看见
//     "它刚起来"和"它起不来"，而不是把 30 秒的启动时间藏进一次请求里。
func ServeAppProxy(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/apps/")
	id := rest
	if i := strings.Index(rest, "/"); i >= 0 {
		id = rest[:i]
	}
	if id == "" {
		http.NotFound(w, r)
		return
	}

	m, ok := appHost.Registry.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errAppNotFound})
		return
	}
	if m.Kind != apphost.KindHosted {
		// 纯前端应用没有端口可转发；它的页面走 /ui/，数据走 /invoke。
		writeJSON(w, http.StatusBadRequest, map[string]string{
			strReqError: "app has no backend to proxy to",
		})
		return
	}

	rt := appHost.Supervisor.Runtime(id)
	if rt.State != apphost.StateRunning || rt.Port == 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			strReqError: "app is not running",
			"runtime":   rt,
		})
		return
	}

	// 有人用这个应用：刷新它的"最后活动时间"，闲置回收就不会把它停掉。
	// 放在转发**之前**：一次转发本身的耗时不该被算成"没人用"。
	appHost.Supervisor.Touch(id)

	// 令牌里钉上当前项目：应用回调平台时没有 cookie，项目不能由它自报，
	// 否则它可以把任意路径说成"我在这个项目里"（见 apphost.Tokens.Issue）。
	token := appHost.Tokens.Issue(id, middleware.GetProjectFromCookie(r))
	proxy := appProxyFor(r, id, rt.Port, token)
	proxy.ServeHTTP(w, r)
}

// platformLoopPort 是平台自己监听的端口，应用回调时用它拼回环地址。
//
// 优先用启动时记下的真实端口：用户前面若有反向代理（nginx 443 → 平台 20000），
// `r.Host` 的端口是 443，拿它拼回环地址会连到代理而不是平台。为 0 时（单测、
// 或启动早期）退回请求里的端口，至少能拼出一个可用的地址。
func platformLoopPort(r *http.Request) int {
	if model.ServerPort > 0 {
		return model.ServerPort
	}
	if r == nil {
		return 0
	}
	if _, portStr, err := net.SplitHostPort(r.Host); err == nil {
		if port, convErr := strconv.Atoi(portStr); convErr == nil && port > 0 {
			return port
		}
	}
	return 0
}

// appProxyFor 构造指向应用端口的反向代理。
func appProxyFor(r *http.Request, id string, port int, token string) *httputil.ReverseProxy {
	target := &url.URL{Scheme: relayProxySchemeHTTP, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}

	// 这两样来自**用户那次请求**，不是改写后的出站请求，所以在进闭包前先算好：
	// 进去之后能拿到的 `out` 已经是给应用看的版本，Host 被改成了应用自己的地址。
	//
	// 平台地址一律报**回环**，不报用户正在访问的那个 host。理由是它描述的是
	// "应用该往哪里回调平台"，而应用和平台在同一台机器上：
	//
	//   - 用户用域名访问（`https://box.example.com:20000`）、用内网 IP 访问、用
	//     mDNS 名字访问，是三种都合法的情况。把这些名字原样交给应用，等于要求
	//     应用自己判定"这个名字是不是指向我这台机器"——而带 NAT 的公网域名解析
	//     出来是路由器的地址，机器自己认不出来，只能拒掉。用户于是看到
	//     "is not on this machine"，明明是从自己机器上打开的。
	//   - 回环地址永远可达、不依赖 DNS、不依赖路由器是否支持 NAT 回环，也不随
	//     用户换域名而失效。应用侧的"只调启动它的平台"这条校验也因此自然成立，
	//     不需要为域名场景放宽。
	//
	// scheme 跟随用户那次请求：TLS 下应用要连 https。证书是签给域名的，所以
	// 应用连 `https://127.0.0.1` 会遇到名字不匹配——那一步由应用侧处理
	// （todo-app 的 callPlatform 在证书校验失败时回退一次，见它的注释）。
	platformURL := ""
	if loopPort := platformLoopPort(r); loopPort > 0 {
		scheme := relayProxySchemeHTTP
		if r.TLS != nil {
			scheme = "https"
		}
		platformURL = scheme + "://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(loopPort))
	}
	projectPath := middleware.GetProjectFromCookie(r)

	p := &httputil.ReverseProxy{
		// 应用可能自己写流式（SSE）响应，而 ReverseProxy 默认只在写满缓冲区时
		// 才 flush 给客户端 ⇒ 用户看到"一屏一起出现"。100ms 足够让流看起来
		// 是流，又不至于把每个小块都单独发一次。
		FlushInterval: 100 * time.Millisecond,
		// 应用挂住时不能让它一直占着这条连接：拨号 5s，等响应头 30s。
		// 与健康检查的 2s 超时不同——这是"服务已经在跑，只是这次请求慢"，
		// 允许用户自己的应用想一想。
		Transport: appProxyTransport(),
		Director: func(out *http.Request) {
			out.URL.Scheme = target.Scheme
			out.URL.Host = target.Host
			// 路径原样保留：应用自己决定怎么解析 /api/apps/<id>/ 之后的片段。
			out.URL.Path = strings.TrimPrefix(out.URL.Path, "/api/apps/"+id)
			if out.URL.Path == "" {
				out.URL.Path = "/"
			}
			out.Host = target.Host

			// 先清掉调用方带进来的平台头，再写我们自己的：这些头的语义是
			// "平台告诉应用它被谁调用、在哪个项目里"，由调用方来写就能伪造
			// 一个别的项目。删的是整族前缀，将来新增的头不会漏。
			for k := range out.Header {
				if strings.HasPrefix(k, "X-Clawbench-") {
					out.Header.Del(k)
				}
			}

			// 不带用户的 cookie，只带作用域令牌和来源应用 id。
			out.Header.Del("Cookie")
			out.Header.Set(appCapabilityHeader, token)
			out.Header.Set(appIDHeader, id)
			// 平台地址与项目归属：两者都只有平台知道，写进头比让应用去猜可靠。
			if platformURL != "" {
				out.Header.Set(appPlatformHeader, platformURL)
			}
			if projectPath != "" {
				out.Header.Set(appProjectHeader, projectPath)
			}
			out.Header.Del("Origin")
		},
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			writeJSON(w, http.StatusBadGateway, map[string]string{
				strReqError: "app did not respond: " + err.Error(),
			})
		},
	}
	return p
}

// appProxyTransport 返回转发到应用端口用的 Transport。
//
// 克隆默认 Transport 而不是自己造一个：连接池、idle 连接回收、代理环境变量
// 这些默认值的细节不值得重新决定一遍。只覆盖两个超时——默认值对"用户自己写的
// 小服务"太长（拨号 30s、等响应头不设限），应用挂住时会一直占着 goroutine。
func appProxyTransport() *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			ResponseHeaderTimeout: 30 * time.Second,
		}
	}
	clone := t.Clone()
	clone.DialContext = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	clone.ResponseHeaderTimeout = 30 * time.Second
	return clone
}

// invokeRequest 是纯前端应用请求平台"代发"的请求体。
type invokeRequest struct {
	// Capability 是要用的能力名，必须在应用清单声明的清单里。
	Capability string `json:"capability"`
	// Payload 是这次调用的参数，原样交给能力实现。
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ServeAppInvoke 是纯前端应用的能力代发入口。
//
// 纯前端应用没有自己的进程，拿不到令牌，它的所有请求都由平台**以真实用户的
// 身份**代发。所以这里做的不是"替应用调用"，而是"先确认这个应用被允许用这项
// 能力，再以当前登录用户的身份去执行"。
//
// 进门校验在 newUserCall，执行见能力执行器（apps_cap_exec.go）。
func ServeAppInvoke(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	c, ok := newUserCall(w, r, "", nil)
	if !ok {
		return
	}
	var req invokeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Capability) == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingCapability")
		return
	}
	spec, ok := capabilityName(req.Capability)
	if !ok || !spec.Invoke {
		writeJSON(w, http.StatusForbidden, map[string]string{
			strReqError: "capability " + req.Capability + " is not available to frontend apps",
		})
		return
	}
	c.Capability = spec
	c.Payload = req.Payload
	if !ok {
		return
	}
	// 清单里没声明一律拒绝：白名单，不是黑名单。
	if !c.Manifest.HasCapability(c.Capability.Name) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			strReqError: "capability " + c.Capability.Name + " is not declared in the app manifest",
		})
		return
	}
	_ = executeCapability(c)
}

// safeProjectPath 把相对路径解析到项目目录内，越界返回 false。
func safeProjectPath(projectPath, rel string) (string, bool) {
	// 词法检查与符号链接检查只有一处实现（apphost.ResolveExistingPath）：
	// 这道检查是"应用能不能碰到别的项目"的边界，曾经因为两份实现各自漏一半
	// 被软链接读穿过，不能再让调用方自己拼一份。
	if strings.TrimSpace(rel) == "" {
		return filepath.Clean(projectPath), true
	}
	abs, err := apphost.ResolveExistingPath(projectPath, rel)
	if err != nil {
		return "", false
	}
	return abs, true
}

// appOwnedAgentIDs lists the agents an app owns right now.
//
// Read BEFORE the delete: afterwards there is nothing left to ask, and the
// probe bookkeeping keyed by those ids has to be dropped too.
func appOwnedAgentIDs(appID string) []string {
	var ids []string
	for _, a := range model.GetAgentList() {
		if a.SourceApp == appID {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// appIDFromPath 从 /api/apps/<id><suffix> 里取出 id。
func appIDFromPath(r *http.Request, suffix string) string {
	p := strings.TrimPrefix(r.URL.Path, appPrefixPath)
	if p == r.URL.Path {
		return ""
	}
	if !strings.HasSuffix(p, suffix) {
		return ""
	}
	id := strings.TrimSuffix(p, suffix)
	if strings.Contains(id, "/") {
		return ""
	}
	return id
}

// ServeAppPrefix 分发 /api/apps/ 下的全部子路径。
//
// 用一个前缀处理而不是逐个注册，是因为应用 id 是运行期数据：路由表在编译期
// 固定，应用在运行期才被装进来，逐个注册就得在每次装应用后重建路由表。
func ServeAppPrefix(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, appPrefixPath)
	if serveAppPlatformRoute(w, r, path) {
		return
	}

	// 删除是对 /api/apps/<id> 本身的 DELETE，没有后缀可匹配，所以单独判一次。
	if r.Method == http.MethodDelete && !strings.Contains(path, "/") && path != "" {
		ServeAppDelete(w, r)
		return
	}

	serveAppSuffixRoute(w, r, path)
}

// serveAppPlatformRoute 处理挂在应用前缀下的平台级能力。
//
// 它们用 "_" 开头避开应用 id：应用 id 只允许小写字母、数字、连字符，所以
// "_ask" 永远不可能是某个应用的名字。返回 true 表示已经处理并写了响应。
func serveAppPlatformRoute(w http.ResponseWriter, r *http.Request, path string) bool {
	route, ok := appPlatformRouteByPath(appPrefixPath + path)
	if !ok {
		return false
	}
	route.Handler(w, r)
	return true
}

// appSuffixRoutes 把「路径后缀 → 应用操作」列成一张表。
//
// 用表而不是一串 case，是为了让「新增一条平台保留后缀」只改一行，也免得
// 每条都重复写一遍 `appIDFromPath(r, 后缀) != ""` 那道守卫（漏一条的症状
// 见下）。
//
// 每条后缀都带 `appIDFromPath(r, "<后缀>") != ""` 这一道：它要求路径正好是
// `<id>/<后缀>` 这一层，再往下嵌套的一律转发给应用自己。
//
// 没有这道判断时只看结尾，于是应用自己的接口只要叫 `.../status`、`.../log`
// 就会被平台抢先处理掉，返回的还是「应用 id 非法」——原因和真实情况毫不相干，
// 极难查。`_upload` 那条一早就加了这道判断（见它自己的注释），其余几条漏了；
// 现在补齐。
var appSuffixRoutes = []struct {
	suffix  string
	handler http.HandlerFunc
}{
	{"/start", ServeAppStart},
	{"/stop", ServeAppStop},
	{"/status", ServeAppStatus},
	// 详情与日志：应用中心的详情页用。它们必须在 /invoke 与默认转发之前匹配，
	// 否则会被当成应用自己的后端路径转发过去（症状是详情页一直转圈：
	// 应用没在跑，转发无处可去）。
	{"/detail", ServeAppDetail},
	{"/log", ServeAppLog},
	{"/restart-on-failure", ServeAppRestartOnFailure},
	{"/invoke", ServeAppInvoke},
	// `_upload` 是平台保留路径：应用页面（沙箱里的纯前端，或带后台应用的页面）
	// 通过父页面桥把图片传上来。以 `_` 开头，与平台其它保留路径同一约定，
	// 带后台应用自己的 `/_upload` 接口会因此被占用——这是刻意的：上传必须由
	// 平台分配路径并做类型校验，不能绕过去直写项目目录。
	//
	// 只在 `<id>/_upload` 这一层拦截（id 不含斜杠）；`api/_upload` 这种应用
	// 自己的嵌套路径仍走转发，否则会把别人的接口吃掉。
	{"/_upload", ServeAppUploadByID},
}

func serveAppSuffixRoute(w http.ResponseWriter, r *http.Request, path string) {
	for _, route := range appSuffixRoutes {
		if strings.HasSuffix(path, route.suffix) && appIDFromPath(r, route.suffix) != "" {
			route.handler(w, r)
			return
		}
	}
	// 页面路径是 `<id>/ui/<文件>`，天然是多段的，所以这里不能照上面那样用
	// appIDFromPath。改判「`/ui/` 之前只有一段」——`<id>/api/ui/x` 这种应用
	// 自己的嵌套路径仍然转发过去，不会被当成平台的页面请求。
	if appUISegment(path) != "" {
		ServeAppUI(w, r)
		return
	}
	ServeAppProxy(w, r)
}

// appUISegment 判断这条路径是不是平台的页面请求（`<id>/ui/...`）。
//
// 返回应用 id（非空表示是）。要求 `/ui/` 之前正好一段，且非空。
func appUISegment(path string) string {
	slash := strings.Index(path, "/ui/")
	if slash <= 0 {
		return ""
	}
	id := path[:slash]
	if strings.Contains(id, "/") {
		return ""
	}
	return id
}

// ServeAppDelete 删掉一个应用：先停进程，再删目录。
//
// 顺序是硬性的。反过来做，进程会继续跑着、占着端口，而平台再也找不到它——
// 那就是孤儿进程。所以这里不提供"只删目录"的选项，哪怕调用方觉得自己已经停过了：
// Stop 本身是幂等的，多停一次没有代价，漏停一次却要人工去清。
func ServeAppDelete(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodDelete) {
		return
	}
	id := appIDFromPath(r, "")
	if id == "" || strings.Contains(id, "/") {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}

	// 幂等停：没在跑、或者根本没有这个应用，都不该挡删除。
	_, _ = appHost.Supervisor.Stop(r.Context(), id)

	// 先收回这个应用的专家，再删目录。反过来会留下「目录没了、专家还在、
	// 技能 / MCP 全失效」的半坏状态；而删专家失败（有会话在跑、它正好是默认）
	// 时目录还在，用户可以处理完再删。
	//
	// 记下删前的 id：探测状态（失败原因 / 在飞标记 / 已问过标记）按专家 id
	// 挂在内存里，重装应用会拿回同一个 id，旧答案会跟着回来。
	appAgentIDs := appOwnedAgentIDs(id)
	if err := appagents.DeleteForApp(id); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{strReqError: err.Error()})
		return
	}
	// 应用自带的流程也一并收回：定义跟着应用走，留着只会变成没人管的孤儿行。
	// 失败不挡删除：行还在也只是多一个只读流程，删掉目录才是用户要的结果。
	if err := workflow.DeleteForApp(id); err != nil {
		slog.Warn("delete app workflows failed", "app", id, "error", err)
	}
	for _, agentID := range appAgentIDs {
		resetAutoProbeBookkeeping(agentID)
	}

	if err := appHost.Registry.Remove(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			strReqError: err.Error(),
		})
		return
	}

	// 应用没了，它建的任务不该继续在后台跑：脚本的工作目录已经不在了，
	// 每一轮都只会失败并留一条执行记录。清不掉不影响应用本身已经删掉这件事，
	// 所以只记日志。
	tasksDeleted := 0
	n, err := service.DeleteTasksByAppID(id)
	if err != nil {
		slog.Warn("delete app tasks failed", "app", id, "error", err)
	} else {
		tasksDeleted = n
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id, "tasksDeleted": tasksDeleted})
}
