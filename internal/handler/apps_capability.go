package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"clawbench/internal/apphost"
)

// 应用能力调用：两条入口、一份实现。
//
// 应用调平台能力有两条进门方式：
//
//   - 纯前端页面经父页面桥发到 /api/apps/<id>/invoke，由平台**以登录用户的
//     身份**代发（appCall.Caller 为调用者身份）；
//   - 带后台应用凭作用域令牌直接打 /api/apps/_*，身份由令牌决定
//     （appCall.Caller 为应用身份，项目来自令牌）。
//
// 两条路过去各写一套参数校验、路径检查与错误码，读文件就是这样分叉出过一次
// 能被软链接绕过的漏洞。现在它们只负责"把请求变成 appCall"，具体怎么做事
// 只有能力执行器一份。
//
// 哪些能力允许哪条路进门，由 apphost 的能力表决定（CapabilitySpec）。

// appCallerKind 区分这次调用是谁发起的。
type appCallerKind int

const (
	// appCallerUser：登录态代发。项目来自当前用户选择的项目（cookie）。
	appCallerUser appCallerKind = iota
	// appCallerApp：应用后端凭令牌。项目来自令牌绑定，请求头说了不算。
	appCallerApp
)

// appCall 是一次已通过"进门校验"的能力调用。
//
// 字段一次装配好，执行器不再回头读 HTTP 请求：这样"项目从哪来""身份是谁"
// 只在入口决定一次，执行器里不可能出现两条路各读一种来源的分叉。
type appCall struct {
	// AppID 是发起调用的应用。
	AppID string
	// Manifest 是该应用的清单（执行器要用它的能力声明与形态）。
	Manifest *apphost.Manifest
	// Capability 是能力名；已按小写归一。
	Capability apphost.CapabilitySpec
	// Kind 是发起者类型。
	Kind appCallerKind
	// ProjectPath 是这次调用作用的项目目录；空串表示没有打开项目。
	ProjectPath string
	// Workspace 是应用的私有目录；纯前端应用为空。
	Workspace string

	// Payload 是 JSON 请求体（invoke 与大多数 _* 接口都是它）。
	Payload json.RawMessage
	// Form 是 multipart 请求（目前只有 file.upload 用）。
	Form *multipart.Form
	// Query 是 URL 查询参数（上传接口用它兜底取 appId）。
	Query url.Values
	// Response 写回给调用方。
	Response http.ResponseWriter
	// Request 是原始请求，只用于拿上下文与日志；执行器不应从它读身份或项目。
	Request *http.Request
}

// capabilityExecutor 是某项能力的唯一实现。
//
// 返回错误表示"能力拒绝了这次调用"，此时执行器负责写出错误响应；返回 nil
// 表示已写出成功响应（流式能力在结束时写出末帧）。
type capabilityExecutor func(c *appCall) error

// capabilityExecutors 是"能力名 → 实现"。与 apphost 的能力表一一对应；
// 两边的完整性由测试钉住（internal/handler/apps_executor_test.go）。
var capabilityExecutors = map[string]capabilityExecutor{
	apphost.CapabilityAppSelf:    execAppSelf,
	apphost.CapabilityFileRead:   execFileRead,
	apphost.CapabilityFileList:   execFileList,
	apphost.CapabilityFileWrite:  execFileWrite,
	apphost.CapabilityAIAsk:      execAIAsk,
	apphost.CapabilityNotify:     execNotify,
	apphost.CapabilityShare:      execShare,
	apphost.CapabilityScript:     execScript,
	apphost.CapabilityChatInject: execChatInject,
	apphost.CapabilityFileUpload: execFileUpload,
	apphost.CapabilityTaskWrite:  execTaskWrite,
	apphost.CapabilityCardRead:   execCardRead,
	apphost.CapabilityNetFetch:   execNetFetch,
}

// executeCapability 执行一次能力调用。调用前已完成进门校验（身份、能力声明、
// 入口形态）。
func executeCapability(c *appCall) error {
	exec, ok := capabilityExecutors[c.Capability.Name]
	if !ok {
		// 能力表里有、执行器没有：这是开发期忘了接线，不是调用方的错。
		writeJSON(c.Response, http.StatusNotImplemented, map[string]string{
			strReqError: "capability " + c.Capability.Name + " is declared but not implemented",
		})
		return nil
	}
	return exec(c)
}

// capabilityName 把能力名归一成表里的写法（大小写不敏感，与清单校验一致）。
func capabilityName(raw string) (apphost.CapabilitySpec, bool) {
	return apphost.LookupCapability(raw)
}

// appPlatformRoute 是挂在 /api/apps/ 下的一条平台级路由。
//
// 这张表同时供三处使用：精确路由注册（handler.go）、前缀分派
// （apps.go 的 serveAppPlatformRoute）和测试用的路由表
// （apps_router_test.go）。以前这三处各写一份 switch/map，新增能力要记得改
// 三遍；现在只改这张表。
type appPlatformRoute struct {
	// Path 是完整路径，如 /api/apps/_ask。
	Path string
	// Capability 是能力表里的名字；空表示不是能力位（目前是 _renderers、_install）。
	Capability string
	// Handler 是入口函数。
	Handler http.HandlerFunc
	// TokenAuth 表示精确注册时要套 appTokenAllowed：浏览器登录态和应用令牌
	// 两种进门方式都接受。false 时按普通登录路由注册。
	TokenAuth bool
	// Exact 表示要在 handler.go 里注册成精确路径。false 的条目只由前缀分派
	// 处理（_renderers 保持原来的入口方式，不新增一条精确路由）。
	Exact bool
}

// appPlatformRoutes 是全部平台级应用路由。
//
// 能力位的 Backend=true 与这里的 Capability 一一对应，由
// apps_capability_test.go 的 TestEveryBackendCapabilityHasAnEntry 钉住。
var appPlatformRoutes = []appPlatformRoute{
	{Path: "/api/apps/_self", Capability: apphost.CapabilityAppSelf, Handler: ServeAppSelf, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_ask", Capability: apphost.CapabilityAIAsk, Handler: ServeAppAsk, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_read", Capability: apphost.CapabilityFileRead, Handler: ServeAppFileRead, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_list", Capability: apphost.CapabilityFileList, Handler: ServeAppFileList, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_write", Capability: apphost.CapabilityFileWrite, Handler: ServeAppFileWrite, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_notify", Capability: apphost.CapabilityNotify, Handler: ServeAppNotify, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_share", Capability: apphost.CapabilityShare, Handler: ServeAppShare, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_script", Capability: apphost.CapabilityScript, Handler: ServeAppScript, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_chat/inject", Capability: apphost.CapabilityChatInject, Handler: ServeAppChatInject, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_upload", Capability: apphost.CapabilityFileUpload, Handler: ServeAppUpload, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_task", Capability: apphost.CapabilityTaskWrite, Handler: ServeAppTaskCreate, TokenAuth: true, Exact: true},
	{Path: "/api/apps/_fetch", Capability: apphost.CapabilityNetFetch, Handler: ServeAppFetch, TokenAuth: true, Exact: true},
	// _renderers 不是能力位：它是卡片 / 工具渲染清单的只读入口，走登录态，
	// 不接应用令牌。保持只由前缀分派，不新增精确路由。
	{Path: "/api/apps/_renderers", Handler: ServeAppRenderers},
	// 安装入口同样不是能力位，方向也相反：它是登录用户给平台装东西，不是应用
	// 调平台。所以不接应用令牌——一条令牌能装应用，等于应用能给自己提权。
	//
	// 与 _renderers 同一个理由不设 Exact：这张表的精确注册是给能力位用的，
	// 非能力的平台路由只由前缀分派处理（整条 /api/apps/ 子树本来就套了登录鉴权）。
	{Path: "/api/apps/_install", Handler: ServeAppInstall},
}

// appPlatformRouteByPath 按完整路径查一条平台路由。
func appPlatformRouteByPath(path string) (appPlatformRoute, bool) {
	for _, route := range appPlatformRoutes {
		if route.Path == path {
			return route, true
		}
	}
	return appPlatformRoute{}, false
}

// appPlatformRouteForCapability 按能力名查它的平台入口。
func appPlatformRouteForCapability(name string) (appPlatformRoute, bool) {
	for _, route := range appPlatformRoutes {
		if route.Capability != "" && strings.EqualFold(route.Capability, name) {
			return route, true
		}
	}
	return appPlatformRoute{}, false
}

// decodeCapabilityPayload 把 JSON 请求体解进 v。
//
// 空请求体按"缺字段"正常解码（各能力自己给出可读的缺字段错误），而不是当成
// InvalidJSON——入口不再需要对 len(payload)==0 做特殊处理。
func decodeCapabilityPayload(c *appCall, v any) bool {
	if len(c.Payload) == 0 {
		return true
	}
	if err := json.Unmarshal(c.Payload, v); err != nil {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "InvalidJSON")
		return false
	}
	return true
}

// readAppPayload 读平台能力请求体 {appId?, payload:{...}}。
//
// 只做"把 JSON 读进来 + 令牌说了算"；应用是否存在、项目是否绑定、能力是否
// 声明，由 newBackendCall 统一确认——两条入口共用同一套进门规则。
//
// 先解成 map 再按类型取值，而不是直接解进行结构体：请求里没有 payload 字段
// （例如 _ask 直接把 prompt 放在最外层）时，结构体版本的零值会让"没有 payload"
// 和"解失败了"难以区分，而 map 版本两种情形一目了然。
func readAppPayload(w http.ResponseWriter, r *http.Request) (appPlatformRequest, bool) {
	var req appPlatformRequest
	if r.Body == nil {
		return req, true
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil || len(raw) > appPlatformMaxBody {
		writeLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "FileTooLargeOrInvalid")
		return req, false
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidJSON")
			return req, false
		}
		if v, ok := body["appId"]; ok {
			_ = json.Unmarshal(v, &req.AppID)
		}
		if v, ok := body["payload"]; ok {
			req.Payload = v
		} else {
			// 老接口（/_ask 的 prompt/stream、/_notify 的 title/body、/_share 的
			// path、/_script 的 script）直接把业务字段放在最外层：整段都当 payload。
			req.Payload = json.RawMessage(raw)
		}
	}
	req.AppID = strings.TrimSpace(req.AppID)
	if tokenID, _, ok := appTokenIdentity(r); ok {
		if req.AppID != "" && req.AppID != tokenID {
			writeJSON(w, http.StatusForbidden, map[string]string{
				strReqError: "app token does not match appId",
			})
			return req, false
		}
		req.AppID = tokenID
	}
	return req, true
}
