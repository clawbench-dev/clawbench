package handler

import (
	"encoding/json"
	"net/http"

	"clawbench/internal/apphost"
	"clawbench/internal/middleware"
)

// 两条入口共用的装配函数。
//
// 入口只做三件事：确认这次调用指向哪个应用、调的是哪项能力、允许走哪条路；
// 然后把结果装成 appCall 交给执行器。参数校验、路径检查、错误码都在执行器
// 一份里完成。

// newUserCall 装配一次"登录态代发"（/api/apps/<id>/invoke）。
//
// 身份是当前登录用户：项目来自用户选的项目，与令牌无关。**带不带后台都能走**：
// 页面一律由平台发出（`ServeAppUI`），所以两种应用的页面在这里没有区别。带后台
// 应用的**后端**不能走这条路——它的身份在令牌里，代发会把它拿到本不该有的能力，
// 下面那一步专门挡它。
func newUserCall(w http.ResponseWriter, r *http.Request, rawCapability string, payload json.RawMessage) (*appCall, bool) {
	// rawCapability 为空时只确认"这是哪个应用"，能力留给调用方解析后再校验。
	if !requireAppHost(w) {
		return nil, false
	}
	id := appIDFromPath(r, "/invoke")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return nil, false
	}
	if _, _, ok := appTokenIdentity(r); ok {
		writeJSON(w, http.StatusForbidden, map[string]string{
			strReqError: "invoke requires a user session; app backends must call the platform endpoints directly",
		})
		return nil, false
	}
	m, ok := appHost.Registry.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errAppNotFound})
		return nil, false
	}
	spec := apphost.CapabilitySpec{}
	if rawCapability != "" {
		var ok bool
		spec, ok = capabilityName(rawCapability)
		if !ok || !spec.Invoke {
			writeJSON(w, http.StatusForbidden, map[string]string{
				strReqError: "capability " + rawCapability + " is not available to app pages",
			})
			return nil, false
		}
	}
	// 带后台的应用有自己的目录：页面经代发调 file.read 这类能力时，路径要相对
	// 应用目录解析。与 newAppCallFor 同一套取值，否则同一个能力经两条入口会
	// 得到不同的路径基准。
	ws := ""
	if m.Kind == apphost.KindHosted {
		ws, _ = appHost.Supervisor.Workspace(m.ID)
	}
	return &appCall{
		AppID:       id,
		Manifest:    m,
		Capability:  spec,
		Kind:        appCallerUser,
		ProjectPath: projectOf(r),
		Workspace:   ws,
		Payload:     payload,
		Query:       r.URL.Query(),
		Response:    w,
		Request:     r,
	}, true
}

// newBackendCall 装配一次"带后台应用凭令牌调用"（/api/apps/_*）。
//
// 请求体的形状由入口自己解析（JSON 或 multipart），这里只做三件共同的事：
// 确认调用归到哪个应用、项目是否绑定、能力是否允许走这条路。
//
// appID 为空时按令牌身份；带令牌进来必须带项目（令牌绑定），否则不知道动谁的数据。
func newBackendCall(w http.ResponseWriter, r *http.Request, appID, capability string) (*appCall, bool) {
	if !requireAppHost(w) {
		return nil, false
	}
	spec, ok := capabilitySpecOrFail(w, capability)
	if !ok {
		return nil, false
	}
	tokenID, project, hasToken := appTokenIdentity(r)
	if hasToken {
		if appID != "" && appID != tokenID {
			writeJSON(w, http.StatusForbidden, map[string]string{strReqError: "app token does not match appId"})
			return nil, false
		}
		appID = tokenID
	}
	if appID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return nil, false
	}
	if hasToken && project == "" {
		writeJSON(w, http.StatusForbidden, map[string]string{strReqError: "an app token must be used with a project context"})
		return nil, false
	}
	// 带后台的每一条入口都必须凭令牌：浏览器登录态走代发（/invoke），不走这里。
	if !hasToken {
		writeJSON(w, http.StatusForbidden, map[string]string{strReqError: "app backend endpoints require an app token"})
		return nil, false
	}
	m, ok := appHost.Registry.Get(appID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "app not found: " + appID})
		return nil, false
	}
	// 清单里没声明就不许调：白名单，不是黑名单。
	if !m.HasCapability(spec.Name) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			strReqError: "capability " + spec.Name + " is not declared in the app manifest",
		})
		return nil, false
	}
	return newAppCallFor(r, w, m, spec, appCallerApp), true
}

// capabilitySpecOrFail 查能力表并检查"允许带后台应用使用"。
func capabilitySpecOrFail(w http.ResponseWriter, capability string) (apphost.CapabilitySpec, bool) {
	spec, ok := capabilityName(capability)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: "capability " + capability + " is not in the capability table"})
		return apphost.CapabilitySpec{}, false
	}
	if !spec.Backend {
		writeJSON(w, http.StatusForbidden, map[string]string{strReqError: "capability " + spec.Name + " is not available to app backends"})
		return apphost.CapabilitySpec{}, false
	}
	return spec, true
}

// newAppCallFor 把清单 + 能力 + 调用方装成一份 appCall。
func newAppCallFor(r *http.Request, w http.ResponseWriter, m *apphost.Manifest, spec apphost.CapabilitySpec, kind appCallerKind) *appCall {
	ws := ""
	if m.Kind == apphost.KindHosted {
		ws, _ = appHost.Supervisor.Workspace(m.ID)
	}
	return &appCall{
		AppID:       m.ID,
		Manifest:    m,
		Capability:  spec,
		Kind:        kind,
		ProjectPath: projectOf(r),
		Workspace:   ws,
		Query:       r.URL.Query(),
		Response:    w,
		Request:     r,
	}
}

// projectOf 取当前调用作用的项目：带后台调用的项目由令牌中间件落进 cookie，
// 代发用用户自己选的项目。两者都走这里，入口不各读一种来源。
func projectOf(r *http.Request) string { return middleware.GetProjectFromCookie(r) }

// serveAppCapability 是带后台应用能力入口的统一外壳：只收 POST、读请求体、
// 由 newBackendCall 统一确认身份/能力声明/项目，然后把载荷交给能力执行器。
// 各入口只在 capability 上有差别，差异化的前置处理直接留在各自函数里再调用它。
func serveAppCapability(w http.ResponseWriter, r *http.Request, capability string) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	req, ok := readAppPayload(w, r)
	if !ok {
		return
	}
	c, ok := newBackendCall(w, r, req.AppID, capability)
	if !ok {
		return
	}
	c.Payload = req.Payload
	_ = executeCapability(c)
}

// ServeAppSelf 处理 POST /api/apps/_self：带后台应用问"我是谁、在哪个项目"。
func ServeAppSelf(w http.ResponseWriter, r *http.Request) {
	serveAppCapability(w, r, apphost.CapabilityAppSelf)
}

// ServeAppFileList 处理 POST /api/apps/_list：带后台应用列项目里的一层目录。
func ServeAppFileList(w http.ResponseWriter, r *http.Request) {
	serveAppCapability(w, r, apphost.CapabilityFileList)
}
