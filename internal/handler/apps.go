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

	"clawbench/internal/apphost"
	"clawbench/internal/middleware"
	"clawbench/internal/service"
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
func SetAppHost(rt *AppHostRuntime) { appHost = rt }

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
			"error": "app hosting is not enabled",
		})
		return false
	}
	return true
}

// appEntry 是列表里的一项。
type appEntry struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Kind         apphost.Kind    `json:"kind"`
	Runtime      apphost.Runtime `json:"runtime"`
	Capabilities []string        `json:"capabilities,omitempty"`
	// Icon 是应用自定义图标的 data URL；没配就是空串，前端退回默认图标。
	Icon   string `json:"icon,omitempty"`
	Broken string `json:"broken,omitempty"`
	// Hidden marks a card-only app: it belongs to the chat, not the dock. It is
	// still listed here so the management panel can show and delete it.
	Hidden bool `json:"hidden,omitempty"`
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

	list := appHost.Registry.List()
	entries := make([]appEntry, 0, len(list))
	for _, m := range list {
		entries = append(entries, appEntry{
			ID:           m.ID,
			Name:         m.Name,
			Description:  m.Description,
			Kind:         m.Kind,
			Runtime:      appHost.Supervisor.Runtime(m.ID),
			Capabilities: m.Capabilities,
			Icon:         appHost.Registry.IconDataURL(m.ID),
			Hidden:       m.Hidden,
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

	writeJSON(w, http.StatusOK, map[string]any{"apps": entries})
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
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		case errors.Is(err, apphost.ErrNoProcess):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeJSON(w, http.StatusRequestTimeout, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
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
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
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
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	writeJSON(w, http.StatusOK, appHost.Supervisor.Runtime(id))
}

// ServeAppUI 把纯前端应用的页面发出去。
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
	if m.Kind != apphost.KindFrontend {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "app is not a frontend app",
		})
		return
	}

	rel := rest[slash+len("/ui/"):]
	if rel == "" {
		rel = m.EntryFile()
	}
	appDir := appHost.Registry.Dir(id)
	// 符号链接也要挡：应用目录是外来的数据，里面放一个指向 /etc 的链接，
	// 词法上完全合法的路径也能把外面的文件发出去。
	full, err := apphost.ResolveExistingPath(appDir, rel)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "path escapes the app directory"})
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

	// 纯前端页面必须能在没有同源权限的沙箱里跑，所以响应头里给足信息：
	// 页面自己不携带任何长期凭证。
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
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	if m.Kind != apphost.KindHosted {
		// 纯前端应用没有端口可转发；它的页面走 /ui/，数据走 /invoke。
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "app has no backend to proxy to",
		})
		return
	}

	rt := appHost.Supervisor.Runtime(id)
	if rt.State != apphost.StateRunning || rt.Port == 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "app is not running",
			"runtime": rt,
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

// appProxyFor 构造指向应用端口的反向代理。
func appProxyFor(r *http.Request, id string, port int, token string) *httputil.ReverseProxy {
	target := &url.URL{Scheme: relayProxySchemeHTTP, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}

	// 这两样来自**用户那次请求**，不是改写后的出站请求，所以在进闭包前先算好：
	// 进去之后能拿到的 `out` 已经是给应用看的版本，Host 被改成了应用自己的地址。
	platformURL := ""
	if r.Host != "" {
		scheme := relayProxySchemeHTTP
		if r.TLS != nil {
			scheme = "https"
		}
		platformURL = scheme + "://" + r.Host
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
				"error": "app did not respond: " + err.Error(),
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
func ServeAppInvoke(w http.ResponseWriter, r *http.Request) {
	m, id, ok := resolveInvokeApp(w, r)
	if !ok {
		return
	}

	var req invokeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Capability == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingCapability")
		return
	}
	if !m.HasCapability(req.Capability) {
		// 清单里没声明一律拒绝：白名单，不是黑名单。
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "capability " + req.Capability + " is not declared in the app manifest",
		})
		return
	}

	dispatchInvoke(w, r, id, m, req)
}

// resolveInvokeApp 校验代发请求指向的应用，返回它的清单与 id。
func resolveInvokeApp(w http.ResponseWriter, r *http.Request) (*apphost.Manifest, string, bool) {
	if !requireAppHost(w) {
		return nil, "", false
	}
	if !requireMethod(w, r, http.MethodPost) {
		return nil, "", false
	}
	id := appIDFromPath(r, "/invoke")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return nil, "", false
	}
	// 这个入口的语义是"平台**以当前登录用户的身份**代发"。应用令牌只回答
	// "哪个应用在调"，不回答"是谁在用"，所以凭令牌进来一律拒绝：否则一个
	// 带后台的应用可以直接用 /invoke 拿到它本来拿不到的 file.read 等能力。
	// 带后台的应用有令牌，走 /_ask、/_notify 这些平台端点是它自己的通道。
	if _, _, ok := appTokenIdentity(r); ok {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "invoke requires a user session; app backends must call the platform endpoints directly",
		})
		return nil, "", false
	}

	m, ok := appHost.Registry.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return nil, "", false
	}
	if m.Kind != apphost.KindFrontend {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "only frontend apps use invoke; hosted apps call the API directly",
		})
		return nil, "", false
	}
	return m, id, true
}

// dispatchInvoke 把一次已校验的能力调用分派给对应的实现。
func dispatchInvoke(w http.ResponseWriter, r *http.Request, id string, m *apphost.Manifest, req invokeRequest) {
	switch strings.ToLower(req.Capability) {
	case apphost.CapabilityAppSelf:
		serveInvokeSelf(w, r, id, m)
	case apphost.CapabilityFileRead:
		serveInvokeFileRead(w, r, req.Payload)
	case apphost.CapabilityFileList:
		serveInvokeFileList(w, r, req.Payload)
	case apphost.CapabilityAIAsk:
		serveInvokeAsk(w, r, req.Payload)
	case apphost.CapabilityNotify:
		serveInvokeNotify(w, r, req.Payload)
	case apphost.CapabilityChatInject:
		serveInvokeChatInject(w, r, req.Payload)
	case apphost.CapabilityTaskWrite:
		// 纯前端也能注册定时任务：任务跑的是平台这边存的脚本，与"应用有没有
		// 自己的进程"无关。脚本的工作目录仍限定在这个应用的 workspace——
		// 而纯前端没有 workspace，所以这里会像 script.run 一样被拒。
		serveInvokeTaskWrite(w, id, req.Payload)
	case apphost.CapabilityCardRead:
		serveInvokeCardRead(w, r, req.Payload)
	case apphost.CapabilityFileWrite:
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "frontend apps have no workspace: they cannot write files",
		})
	default:
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "unknown capability " + req.Capability,
		})
	}
}

// serveInvokeSelf 返回"我是谁"。
func serveInvokeSelf(w http.ResponseWriter, r *http.Request, id string, m *apphost.Manifest) {
	writeJSON(w, http.StatusOK, map[string]any{
		"appId":        id,
		"appName":      m.Name,
		"kind":         m.Kind,
		"projectPath":  middleware.GetProjectFromCookie(r),
		"capabilities": m.Capabilities,
		// 纯前端没有目录，如实回答"没有"，而不是给一个空字符串让人以为
		// 是"暂时没内容"。
		"workspace": nil,
	})
}

// serveInvokeFileRead 以当前用户身份读一个项目文件。
func serveInvokeFileRead(w http.ResponseWriter, r *http.Request, payload json.RawMessage) {
	var p struct {
		Path string `json:"path"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no project selected"})
		return
	}
	if p.Path == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}

	abs, ok := safeProjectPath(projectPath, p.Path)
	if !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "path escapes the project"})
		return
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "cannot read file"})
		return
	}
	// 截断是必要的：代发的读是"给页面看一眼"，不是"下载"。
	const maxRead = 256 << 10
	truncated := false
	if len(data) > maxRead {
		data = data[:maxRead]
		truncated = true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      p.Path,
		"content":   string(data),
		"truncated": truncated,
	})
}

// safeProjectPath 把相对路径解析到项目目录内，越界返回 false。
func safeProjectPath(projectPath, rel string) (string, bool) {
	if strings.ContainsRune(rel, '\\') {
		return "", false
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", false
	}
	abs := filepath.Join(projectPath, clean)
	relBack, err := filepath.Rel(projectPath, abs)
	if err != nil || relBack == ".." || strings.HasPrefix(relBack, ".."+string(filepath.Separator)) {
		return "", false
	}
	return abs, true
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
	switch path {
	case "_ask":
		ServeAppAsk(w, r)
	case "_notify":
		ServeAppNotify(w, r)
	case "_share":
		ServeAppShare(w, r)
	case "_script":
		ServeAppScript(w, r)
	case "_chat/inject":
		ServeAppChatInject(w, r)
	case "_upload":
		ServeAppUpload(w, r)
	case "_task/list":
		ServeAppTaskList(w, r)
	case "_task":
		ServeAppTaskCreate(w, r)
	case "_task/delete":
		ServeAppTaskDelete(w, r)
	case "_cards":
		ServeAppCards(w, r)
	default:
		return false
	}
	return true
}

// serveAppSuffixRoute 按路径后缀把请求交给对应的应用操作。
func serveAppSuffixRoute(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case strings.HasSuffix(path, "/start"):
		ServeAppStart(w, r)
	case strings.HasSuffix(path, "/stop"):
		ServeAppStop(w, r)
	case strings.HasSuffix(path, "/status"):
		ServeAppStatus(w, r)
	case strings.HasSuffix(path, "/invoke"):
		ServeAppInvoke(w, r)
	// `_upload` 是平台保留路径：应用页面（沙箱里的纯前端，或带后台应用的页面）
	// 通过父页面桥把图片传上来。以 `_` 开头，与平台其它保留路径同一约定，
	// 带后台应用自己的 `/_upload` 接口会因此被占用——这是刻意的：上传必须由
	// 平台分配路径并做类型校验，不能绕过去直写项目目录。
	//
	// 只在 `<id>/_upload` 这一层拦截（id 不含斜杠）；`api/_upload` 这种应用
	// 自己的嵌套路径仍走转发，否则会把别人的接口吃掉。
	case strings.HasSuffix(path, "/_upload") && appIDFromPath(r, "/_upload") != "":
		ServeAppUploadByID(w, r)
	case strings.Contains(path, "/ui/"):
		ServeAppUI(w, r)
	default:
		ServeAppProxy(w, r)
	}
}

// serveInvokeAsk 是纯前端应用对 ai.ask 的代发。
//
// 它**不**再走一遍 ServeAppAsk：那条路要求一个 HTTP 请求体，而这里拿到的是
// 已经解出来的 payload。所以两边共用 askOnce，入口各自负责解析与上限——
// 共用实现、不共用外壳，这样参数校验只有一份，而两种调用形态各自成立。
func serveInvokeAsk(w http.ResponseWriter, r *http.Request, payload json.RawMessage) {
	var p struct {
		Prompt string `json:"prompt"`
		Stream bool   `json:"stream"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	p.Prompt = strings.TrimSpace(p.Prompt)
	if p.Prompt == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPrompt")
		return
	}
	if len(p.Prompt) > appAskMaxPrompt {
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return
	}
	if p.Stream {
		serveAskStream(w, r, p.Prompt)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), appAskTimeout)
	defer cancel()

	text, err := askOnce(ctx, p.Prompt)
	if err != nil {
		writeAskError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		liveNoteTextKey:  text,
		"sessionCreated": false,
	})
}

// serveInvokeNotify 是纯前端应用对 notify.write 的代发。
func serveInvokeNotify(w http.ResponseWriter, r *http.Request, payload json.RawMessage) {
	var p struct {
		Title     string `json:"title"`
		Body      string `json:"body"`
		EventID   string `json:"eventId"`
		EventType string `json:"eventType"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	p.Title = strings.TrimSpace(p.Title)
	if p.Title == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}
	if len(p.Title) > appNotifyMaxTitle || len(p.Body) > appNotifyMaxBody {
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return
	}
	if p.EventID == "" {
		p.EventID = newAppEventID()
	}

	stored := service.StoreNotification(service.NotificationRecord{
		EventID:   p.EventID,
		Kind:      service.NotificationKindApp,
		EventType: p.EventType,
		Title:     p.Title,
		Body:      p.Body,
		ProjectID: currentProjectID(r),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"stored":    stored,
		"duplicate": !stored,
		"eventId":   p.EventID,
	})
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

	if err := appHost.Registry.Remove(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": err.Error(),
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

// serveInvokeChatInject 是纯前端应用对 chat.inject 的代发。
//
// 它和 /api/apps/_chat/inject 共用同一条语义：**只放进输入框，不发送**。
// 差别只在于入口——纯前端的页面自己发不了请求，得由平台代发。
func serveInvokeChatInject(w http.ResponseWriter, r *http.Request, payload json.RawMessage) {
	var p struct {
		Text  string          `json:"text"`
		Files []appInjectFile `json:"files"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	p.Text = strings.TrimSpace(p.Text)
	files, ok := normalizeInjectedFiles(w, r, p.Files)
	if !ok {
		return
	}
	if p.Text == "" && len(files) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingText")
		return
	}
	if len(p.Text) > appAskMaxPrompt {
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": true, liveNoteTextKey: p.Text, "files": files, "sent": false})
}

// serveInvokeTaskWrite 是纯前端应用对 task.write 的代发。
//
// 纯前端没有 workspace，任务脚本因此无处可跑——这条路径对它没有实际用处，
// 但入口仍然存在并给出明确原因，而不是"不认识这个能力"。用户看不出两者的
// 区别，而后者会让人以为清单写错了。
func serveInvokeTaskWrite(w http.ResponseWriter, id string, payload json.RawMessage) {
	if _, ok := appHost.Registry.Get(id); !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	ws, err := appHost.Supervisor.Workspace(id)
	if err != nil || ws == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "this app has no workspace: task scripts run there",
		})
		return
	}
	_ = payload
	writeJSON(w, http.StatusBadRequest, map[string]string{
		"error": "frontend apps cannot register tasks: their scripts would have nowhere to run",
	})
}
