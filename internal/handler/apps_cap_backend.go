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

// decodePlatformRequest 解析平台级能力请求 {appId?, payload:{...}}。
//
// 它只做"把 JSON 读进来 + 令牌说了算"；应用是否存在、项目是否绑定、能力是否
// 声明，都由 newBackendCall 统一确认（与代发共用同一套进门规则）。
// 保留它是因为上传等入口需要先读请求体、再解析 multipart。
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
				strReqError: "app token does not match appId",
			})
			return false
		}
		req.AppID = tokenID
	}
	if req.AppID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return false
	}
	return true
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
				strReqError: "an app token must be used with a project context",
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

// ServeAppShare 处理 POST /api/apps/_share：给应用 workspace 里的一个文件
// 生成免登录只读链接。只允许应用自己的 workspace。
func ServeAppShare(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityShare)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// shareWorkspaceFile 是分享能力的唯一实现。
func shareWorkspaceFile(c *appCall, rel string) error {
	if rel == "" {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "MissingPath")
		return nil
	}
	if !model.FeaturePolicy.ShareAllowFiles {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusConflict, "ShareFilesDisabled")
		return nil
	}
	ws := c.Workspace
	if ws == "" {
		ws = appWorkspaceDir(c.AppID)
	}
	if ws == "" {
		writeJSON(c.Response, http.StatusBadRequest, map[string]string{
			strReqError: "this app has no workspace: share links point inside it",
		})
		return nil
	}
	abs, err := apphost.ResolveExistingPath(ws, rel)
	if err != nil {
		writeJSON(c.Response, http.StatusForbidden, map[string]string{
			strReqError: "path escapes the app workspace",
		})
		return nil //nolint:nilerr // the failure is already written as the response
	}
	if st, statErr := os.Stat(abs); statErr != nil || st.IsDir() {
		writeJSON(c.Response, http.StatusNotFound, map[string]string{strReqError: "not a shareable file"})
		return nil //nolint:nilerr // the failure is already written as the response
	}
	token, _, err := service.UpsertFileShare(abs, filepath.Base(abs), filepath.Dir(abs), c.ProjectPath)
	if err != nil {
		writeJSON(c.Response, http.StatusInternalServerError, map[string]string{strReqError: "cannot create share link"})
		return nil //nolint:nilerr // the failure is already written as the response
	}
	writeJSON(c.Response, http.StatusOK, map[string]any{"token": token, "url": "/share/" + token})
	return nil
}

// ServeAppScript 处理 POST /api/apps/_script：在应用的 workspace 里跑一小段脚本。
// 工作目录是起点，不是沙箱。
func ServeAppScript(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityScript)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// runWorkspaceScript 是脚本能力的唯一实现。
func runWorkspaceScript(c *appCall, script string, timeoutMs int) error {
	if strings.TrimSpace(script) == "" {
		writeJSON(c.Response, http.StatusBadRequest, map[string]string{strReqError: "script is empty"})
		return nil
	}
	if len(script) > appScriptMaxScript {
		writeJSON(c.Response, http.StatusBadRequest, map[string]string{strReqError: "script is too long"})
		return nil
	}
	timeout := appScriptDefaultTimeout
	if timeoutMs > 0 {
		timeout = time.Duration(timeoutMs) * time.Millisecond
		if timeout > appScriptMaxTimeout {
			timeout = appScriptMaxTimeout
		}
	}
	ws := c.Workspace
	if ws == "" {
		ws = appWorkspaceDir(c.AppID)
	}
	if ws == "" {
		writeJSON(c.Response, http.StatusBadRequest, map[string]string{
			strReqError: "this app has no workspace: scripts run there",
		})
		return nil
	}
	res := service.RunTaskScript(c.Request.Context(), script, ws, timeout)
	writeJSON(c.Response, http.StatusOK, map[string]any{
		"outcome":   scriptOutcomeName(res.Outcome),
		"exitCode":  res.ExitCode,
		"stdout":    truncateOutput(res.Stdout),
		"stderr":    truncateOutput(res.Stderr),
		"truncated": res.StdoutTruncated || res.StderrTruncated,
	})
	return nil
}

// ServeAppChatInject 处理 POST /api/apps/_chat/inject：把文字和图片放进聊天
// 输入框（不发送）。
func ServeAppChatInject(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityChatInject)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// queueChatInjection 是聊天注入能力的唯一实现。
func queueChatInjection(c *appCall, text string, files []appInjectFile) error {
	text = strings.TrimSpace(text)
	norm, ok := normalizeInjectedFilesFor(c, files)
	if !ok {
		return nil
	}
	if text == "" && len(norm) == 0 {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "MissingText")
		return nil
	}
	if len(text) > appAskMaxPrompt {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return nil
	}
	writeJSON(c.Response, http.StatusOK, map[string]any{
		"queued":        true,
		liveNoteTextKey: text,
		"files":         norm,
		"sent":          false,
	})
	return nil
}

// ServeAppFileRead 处理 POST /api/apps/_read：读当前项目里的一个文件。
func ServeAppFileRead(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityFileRead)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// ServeAppFileWrite 处理 POST /api/apps/_write：写当前项目里的一个文件。
func ServeAppFileWrite(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, apphost.CapabilityFileWrite)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// appWorkspaceDir 返回一个带后台应用的 workspace；纯前端或目录缺失时为空串。
func appWorkspaceDir(id string) string {
	m, ok := appHost.Registry.Get(id)
	if !ok || m.Kind != apphost.KindHosted {
		return ""
	}
	ws := filepath.Join(appHost.Registry.Dir(id), apphost.WorkspaceDirName)
	if st, err := os.Stat(ws); err != nil || !st.IsDir() {
		return ""
	}
	return ws
}

// scriptOutcomeName 把脚本结果枚举翻成调用方能读的字符串。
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

// truncateOutput 截断脚本输出。
func truncateOutput(s string) string {
	if len(s) <= appScriptMaxOutput {
		return s
	}
	return s[:appScriptMaxOutput] + "\n… (truncated)"
}
