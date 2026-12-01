//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clawbench/internal/apphost"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// 应用 → 平台的其余几项能力：分享链接、跑脚本、聊天区注入、系统推送。
//
// 与 /_ask、/_notify 一样挂在 /api/apps/_ 前缀下："_" 不可能是应用 id 的首字符
// （清单只允许小写字母、数字、连字符，且必须以字母或数字开头），所以这几个路径
// 永远撞不上某个应用。

// appProjectCookieName 是"当前项目"那个 cookie 的名字。
//
// 与 middleware.GetProjectFromCookie 里的字面量必须一致——那一处是唯一读它的
// 地方。写成常量是为了让"这里塞进去的名字"和"那边读出来的名字"有一处对不上时
// 编译器不会拦、但代码里能一眼看出是同一样东西。
const appProjectCookieName = "clawbench_project"

const (
	// appScriptMaxOutput 是返回给调用方的输出上限。脚本本身在 service 那一层
	// 已经被截断过一次（cappedBuffer），这里再限一次是因为 HTTP 响应要落到
	// 界面上，几百 KB 的 stdout 没人看得完。
	appScriptMaxOutput = 64 * 1024
	// appScriptDefaultTimeout 与任务脚本的默认值对齐：都是"跑一小段命令"的量级。
	appScriptDefaultTimeout = 30 * time.Second
	// appScriptMaxTimeout 是调用方能申请的上限。给得比任务脚本短，因为这里
	// 是同步等结果的——用户盯着界面，等过一分钟就会以为卡死了。
	appScriptMaxTimeout = 2 * time.Minute
	// appScriptMaxScript 是一段脚本本身的长度上限。设限是为了让"我把它整个
	// 项目的代码贴进来了"在边界上失败，而不是变成一个巨大的数据库行。
	appScriptMaxScript = 64 * 1024
	// appPlatformMaxBody 是这几条能力接口的请求体上限。它们都要求登录态或应用
	// 令牌，但一个写坏的应用可以把整个项目目录塞进 payload：解码器不设限时会
	// 按需把整段读进内存。给得比页面桥（1MB）宽，够放脚本与任务提示词。
	appPlatformMaxBody = 4 << 20
)

type appPlatformRequest struct {
	AppID   string          `json:"appId"`
	Payload json.RawMessage `json:"payload"`
}

// decodePlatformRequest 解析平台级能力请求，并确认 appId 是一个真实存在的应用。
//
// 为什么要 appId：这几项能力是**给应用用的**，请求必须能归到某个应用名下，
// 否则日志里只剩一个没有来源的调用。
//
// 凭令牌进来的请求，**身份以令牌为准**：令牌里写着它是谁，请求体里的 appId
// 只能与之一致，不能指向另一个应用。否则应用 A 能拿自己的令牌去跑应用 B 的
// 脚本、给 B 的 workspace 建分享链接——同一台机器上应用之间的隔离就没了。
// 浏览器（登录态）没有令牌，appId 由调用方指定，这是允许的：它读的是同一份清单。
func decodePlatformRequest(w http.ResponseWriter, r *http.Request, req *appPlatformRequest) bool {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, appPlatformMaxBody)
	}
	if !decodeJSON(w, r, req) {
		return false
	}
	req.AppID = strings.TrimSpace(req.AppID)
	if tokenID, _, ok := appTokenIdentity(r); ok {
		if req.AppID != "" && req.AppID != tokenID {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "app token does not match appId",
			})
			return false
		}
		req.AppID = tokenID
	}
	if req.AppID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return false
	}
	if _, ok := appHost.Registry.Get(req.AppID); !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found: " + req.AppID})
		return false
	}
	return true
}

// requireAppCapability 确认应用在清单里声明了这项能力。
//
// 白名单，不是黑名单：没声明的一律不许。两条进门方式（浏览器登录态、应用令牌）
// 读的是同一份清单，所以都在这里查——只查其中一条，等于给另一条留了后门。
func requireAppCapability(w http.ResponseWriter, appID, capability string) bool {
	m, ok := appHost.Registry.Get(appID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found: " + appID})
		return false
	}
	if !m.HasCapability(capability) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "capability " + capability + " is not declared in the app manifest",
		})
		return false
	}
	return true
}

// ServeAppShare 处理 POST /api/apps/_share：给应用 workspace 里的一个文件
// 生成免登录只读链接。
//
// **只允许应用自己的 workspace**：路径从 workspace 解析，绝不接受任意绝对路径。
// 否则一个应用能给别人项目里的文件建链接，等于绕过了项目隔离。
func ServeAppShare(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req appPlatformRequest
	if !decodePlatformRequest(w, r, &req) {
		return
	}
	if !requireAppCapability(w, req.AppID, apphost.CapabilityShare) {
		return
	}

	var p struct {
		Path string `json:"path"`
	}
	if len(req.Payload) > 0 {
		if err := json.Unmarshal(req.Payload, &p); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return
		}
	}
	if strings.TrimSpace(p.Path) == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}

	if !model.FeaturePolicy.ShareAllowFiles {
		writeLocalizedErrorf(w, r, http.StatusConflict, "ShareFilesDisabled")
		return
	}

	abs, err := apphost.ResolveExistingPath(filepath.Join(appHost.Registry.Dir(req.AppID), "workspace"), p.Path)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "path escapes the app workspace",
		})
		return
	}
	if st, statErr := os.Stat(abs); statErr != nil || st.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not a shareable file"})
		return
	}

	token, _, err := service.UpsertFileShare(abs, filepath.Base(abs), filepath.Dir(abs), middleware.GetProjectFromCookie(r))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot create share link"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"url":   "/share/" + token,
	})
}

// ServeAppScript 处理 POST /api/apps/_script：在应用的 workspace 里跑一小段脚本。
//
// **工作目录是起点，不是沙箱**：脚本以服务进程的权限运行，一句 `cd ../..`
// 就能离开 workspace。它划的是"默认在哪做事"与超时/输出上限，不是权限边界——
// 能写清单的应用本来就是用户自己信任的代码，但这不改变上面这句话。
//
// 超时上限比任务脚本更短，输出被截断，因为用户在这里是同步等结果的。
func ServeAppScript(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req appPlatformRequest
	if !decodePlatformRequest(w, r, &req) {
		return
	}
	if !requireAppCapability(w, req.AppID, apphost.CapabilityScript) {
		return
	}

	var p struct {
		Script  string `json:"script"`
		Timeout int    `json:"timeoutMs"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
		return
	}
	if strings.TrimSpace(p.Script) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "script is empty"})
		return
	}

	timeout := appScriptDefaultTimeout
	if p.Timeout > 0 {
		timeout = time.Duration(p.Timeout) * time.Millisecond
		if timeout > appScriptMaxTimeout {
			timeout = appScriptMaxTimeout
		}
	}

	// 纯前端应用没有 workspace，脚本无处可跑。
	ws := appWorkspaceDir(req.AppID)
	if ws == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "this app has no workspace: scripts run there",
		})
		return
	}

	res := service.RunTaskScript(r.Context(), p.Script, ws, timeout)
	writeJSON(w, http.StatusOK, map[string]any{
		"outcome":   scriptOutcomeName(res.Outcome),
		"exitCode":  res.ExitCode,
		"stdout":    truncateOutput(res.Stdout),
		"stderr":    truncateOutput(res.Stderr),
		"truncated": res.StdoutTruncated || res.StderrTruncated,
	})
}

// appWorkspaceDir 返回一个带后台应用的 workspace；纯前端或目录缺失时为空串。
func appWorkspaceDir(id string) string {
	m, ok := appHost.Registry.Get(id)
	if !ok || m.Kind != apphost.KindHosted {
		return ""
	}
	ws := filepath.Join(appHost.Registry.Dir(id), "workspace")
	if st, err := os.Stat(ws); err != nil || !st.IsDir() {
		return ""
	}
	return ws
}

// scriptOutcomeName 把脚本结果枚举翻成调用方能读的字符串。
//
// 不能直接 `string(res.Outcome)`：那是个 int 枚举，转出来是单个控制字符，
// 调用方拿到一串乱码却不知道脚本到底怎么结束的。
func scriptOutcomeName(o service.ScriptOutcome) string {
	switch o {
	case service.ScriptSucceeded:
		return "succeeded"
	case service.ScriptFailed:
		return "failed"
	case service.ScriptTimedOut:
		return "timedOut"
	case service.ScriptCanceled:
		return "canceled"
	default:
		return "unknown"
	}
}

func truncateOutput(s string) string {
	if len(s) <= appScriptMaxOutput {
		return s
	}
	return s[:appScriptMaxOutput] + "\n… (truncated)"
}

// ServeAppChatInject 处理 POST /api/apps/_chat/inject：把一段文字放进聊天输入框。
//
// 只是"放进去"，不发送。发送是用户的动作，应用没有权力替他按回车——这与项目
// 里所有"从外部往聊天区塞内容"的路径保持一致（拖拽、分享导入、粘贴都只进待
// 发送区）。
//
// 真正把文字送进输入框的是前端 `injectChatInput`。服务端这里返回的是一个指令，
// 由前端在收到响应后执行：服务端没有 vue 的状态，也不该去猜。
func ServeAppChatInject(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req appPlatformRequest
	if !decodePlatformRequest(w, r, &req) {
		return
	}
	// 带后台应用凭令牌调用时必须声明 chat.inject。浏览器（登录态）请求不查：
	// 它可能是平台自己或用户在调，不是“某个应用在用能力”。
	if _, _, ok := appTokenIdentity(r); ok {
		if !requireAppCapability(w, req.AppID, apphost.CapabilityChatInject) {
			return
		}
	}
	var p struct {
		Text  string          `json:"text"`
		Files []appInjectFile `json:"files"`
	}
	if err := json.Unmarshal(req.Payload, &p); err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
		return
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
	writeJSON(w, http.StatusOK, map[string]any{
		"queued":        true,
		liveNoteTextKey: p.Text,
		"files":         files,
		// 说明这不是"已发送"：前端把它塞进输入框后，用户还要自己按发送。
		"sent": false,
	})
}

// tokenAppID 从「应用令牌」里认出是哪个应用在调；不是应用请求时返回空串。
//
// # 为什么需要这条路
//
// 带后台的应用回调平台时只有令牌、没有用户的 cookie（平台在转发时**故意**
// 把 cookie 去掉了，见 apps.go 的 Director）。但 /api/apps/_ask 这些平台接口
// 挂在需要登录的路由表里，于是应用后端一调就 401——应用被赋予了"回调平台"
// 的能力，却没有一条"凭令牌进来"的通道。
//
// # 它不等于用户身份
//
// 令牌只回答"哪个应用在调"，不回答"是谁在用"。所以拿到 appID 之后仍然
// 必须有项目归属（`X-ClawBench-Project`），没有就拒——不能让一个应用凭令牌
// 直接操作任意项目。
// appTokenIdentity 从「应用令牌」里认出"哪个应用、在哪个项目里"。
//
// 项目来自**签发那一刻**（见 apps.go 的 ServeAppProxy），不是请求头：应用回调
// 平台时没有 cookie，如果项目由它自报，任何应用都能声称自己在另一个项目里。
func appTokenIdentity(r *http.Request) (appID, project string, ok bool) {
	if appHost == nil || appHost.Tokens == nil {
		return "", "", false
	}
	tok := r.Header.Get(appCapabilityHeader)
	if tok == "" {
		return "", "", false
	}
	id, proj, err := appHost.Tokens.Verify(tok)
	if err != nil || id == "" {
		return "", "", false
	}
	return id, proj, true
}

// appRequestAllowed 判断一次平台能力调用是否该放行。
//
// 两条路：
//  1. 浏览器/已登录客户端直接调（有登录态）——由路由的中间件保证；
//  2. 应用后端持令牌回调——令牌里必须带着签发时绑定的项目。
//
// 第二条只对带后台的应用开放：纯前端没有进程，也就不可能有令牌。
func appRequestAllowed(w http.ResponseWriter, r *http.Request) bool {
	if _, project, ok := appTokenIdentity(r); ok {
		// 没有项目就不知道它要动谁的数据。项目由令牌决定，请求头说了不算。
		if project == "" {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "an app token must be used with a project context",
			})
			return false
		}
		return true
	}
	// 不是令牌请求：走登录态判断（与其它接口一致）。
	if middleware.IsAuthenticated(r) {
		return true
	}
	model.WriteError(w, model.Unauthorized(nil))
	return false
}

// appTokenAllowed 让一条平台能力接口同时接受"登录态"和"应用令牌"两种进门方式。
//
// 浏览器调（有 cookie）走 IsAuthenticated；应用后端调（只有令牌）走
// appTokenIdentity。两条都不满足就 401，和别的接口一样。
func appTokenAllowed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !appRequestAllowed(w, r) {
			return
		}
		// 下游一律用 GetProjectFromCookie 读项目，所以把令牌里绑定的项目落进
		// 一个同名 cookie。**覆盖而不是追加**：应用自己完全可以往 Cookie 头里
		// 塞一个别的项目，追加的话读到的会是它塞的那个。
		//
		// 只在这个中间件里补，不改进 GetProjectFromCookie 本身：那个函数是
		// "读用户选的项"，不该认识应用令牌这套东西。
		if _, project, ok := appTokenIdentity(r); ok && project != "" {
			// 值要和 GetProjectFromCookie 的读法对齐：它会做 URL 解码，
			// 所以这里也按 URL 编码写进去，两边才不会对同一段路径理解不同。
			r.Header.Del("Cookie")
			r.AddCookie(&http.Cookie{
				Name:  model.ScopedCookieName(appProjectCookieName),
				Value: url.QueryEscape(project),
			})
		}
		next(w, r)
	}
}
