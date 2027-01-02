package browser

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
)

// maxResultBody 是 /api/browser/result 的请求体上限。
//
// 截图是 JPEG 的 base64（客户端已缩到 1280px、压过质量），一张正常不超过
// 几百 KB；给 8MB 的余量是为了「压不下来的长图」也能交回来，而不是让一次
// 截图把结果悄悄丢掉。再大就是异常，直接拒。
const maxResultBody = 8 << 20

// MountRoutes 挂载浏览器功能的 HTTP 接口。
//
// 由 plugins 注册表驱动：handler.RegisterRoutes 构造好 Mount 之后遍历
// plugins.All()，调到本函数（见 handler/mount_builtin.go）。
func MountRoutes(m plugins.Mount) {
	// 认领 / 放弃 / 状态：浏览器里的人在界面上点的（登录态）。
	m.Auth("/api/browser/claim", serveClaim)
	m.Auth("/api/browser/mode", serveMode)
	m.Auth("/api/browser/release", serveRelease)
	m.Auth("/api/browser/state", serveState)
	// 列出可用设备 / 选定本次会话用哪一台：给 AI 的工具用（MCP 令牌）。
	m.Auth("/api/browser/clients", serveClients)
	m.Auth("/api/browser/select", serveSelect)
	// 执行一条命令：MCP 子进程（带 MCP 令牌）调，阻塞到有结果或超时。
	m.Auth("/api/browser/exec", serveExec)
	// 交回结果：浏览器页签执行完自己 POST 回来（登录态）。
	m.Auth("/api/browser/result", serveResult)
}

type claimRequest struct {
	ClientID string `json:"client_id"`
	// Label 是这台设备自报的显示名（主机名 / 手机型号），可选。
	Label string `json:"label,omitempty"`
	// Platform 是这台设备的平台（electron / android / harmonyos / web），可选。
	Platform string `json:"platform,omitempty"`
	// Mode 是浏览器网络模式（client / server），可选：老壳不报。
	Mode string `json:"mode,omitempty"`
}

// serveClaim 处理 POST /api/browser/claim：认领浏览器（这台设备打开了页签）。
func serveClaim(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req claimRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.ClientID == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	Default().Claim(req.ClientID, req.Label, req.Platform, req.Mode)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type modeRequest struct {
	ClientID string `json:"client_id"`
	Mode     string `json:"mode"`
}

// serveMode 处理 POST /api/browser/mode：这台设备的浏览器网络模式变了
// （用户在页签上切换开关）。只记下来给 browser_clients 与自动切换判断用。
func serveMode(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req modeRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.ClientID == "" || normalizeMode(req.Mode) == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	Default().SetMode(req.ClientID, req.Mode)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// serveRelease 处理 POST /api/browser/release：放弃认领（页签关掉 / 页面卸载）。
func serveRelease(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req claimRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	Default().Release(req.ClientID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// serveState 处理 GET /api/browser/state：此刻有哪些设备可用、谁开着页签。
func serveState(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	clients := Default().Clients()
	if clients == nil {
		clients = []ClientInfo{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"clients": clients})
}

// serveClients 处理 GET /api/browser/clients：列出可用设备（browser_clients 工具）。
//
// 只认 MCP 令牌：这是给 AI 用的入口。
func serveClients(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	if !middleware.IsMCPTokenRequest(r) {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	sessionID := mcpSessionID(r)
	clients := Default().Clients()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"text": formatClients(clients, Default().Selected(sessionID)),
	})
}

// mcpSessionID 取这次 MCP 调用属于哪个会话（带不出来就是空串）。
func mcpSessionID(r *http.Request) string {
	if id, ok := middleware.MCPSessionID(r); ok {
		return id
	}
	return ""
}

type selectRequest struct {
	// Client 认短编号、完整 client_id 和名字。
	Client string `json:"client"`
}

// serveSelect 处理 POST /api/browser/select：把这次会话的目标定为某台设备
// （browser_use_client 工具）。
func serveSelect(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if !middleware.IsMCPTokenRequest(r) {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	var req selectRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.Client == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	target, err := Default().Select(mcpSessionID(r), req.Client)
	if err != nil {
		writeRawConflict(w, err.Error())
		return
	}
	tab := "页签没开，下一道命令会请它打开"
	if target.TabOpen {
		tab = "页签已开"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"text": "已选中客户端 " + target.ID + "（" + target.Name + "，" + tab + "）。接下来这次会话的浏览器命令都会发给它",
	})
}

type execRequest struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
	// ClientID 可选：临时指定这一条命令发给哪台设备（不改会话选中）。
	ClientID string `json:"client_id,omitempty"`
}

// serveExec 处理 POST /api/browser/exec：执行一条浏览器命令。
//
// 只接受带 MCP 令牌的调用方（与 internal/secretrequest 的凭证接口同一套）：
// 这是给 AI 用的入口，浏览器自己没有理由调它。
func serveExec(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if !middleware.IsMCPTokenRequest(r) {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	var req execRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	res, err := Default().Exec(r.Context(), mcpSessionID(r), req.ClientID, req.Name, req.Args)
	if err != nil {
		writeExecError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"text":         res.Text,
		"image_base64": res.ImageBase64,
	})
}

// writeExecError 把执行失败映射成给模型看的状态码与文本。
//
// 离线 / 超时都是 409（「这次没做成，可以再试或换个做法」），不是 403：
// 403 会被模型读成「我没权限」，于是它不再尝试，用户也看不到该做的那一步
// （去开页签）。与 internal/confirm 的分派同一条理由。
func writeExecError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNoOwner):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserNoClient")
	case errors.Is(err, ErrTimeout):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserTimeout")
	case errors.Is(err, ErrShuttingDown):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserShuttingDown")
	case errors.Is(err, ErrNoClientSelected),
		errors.Is(err, ErrTargetOffline),
		errors.Is(err, ErrUnknownClient),
		errors.Is(err, ErrTabNotOpened):
		// 这些错误的文本里带着可用设备清单（模型据此重选），不能被本地化
		// 文案替换掉。
		slog.Info("browser: 目标设备不可用", "err", err.Error())
		writeRawConflict(w, err.Error())
	default:
		// 客户端自己报的失败原因：原样转达，别吞掉（那是唯一能说明
		// 「页面里到底哪一步不对」的信息）。
		slog.Info("browser: 客户端执行失败", "err", err.Error())
		writeRawConflict(w, err.Error())
	}
}

// writeRawConflict 把一句原文作为 409 的交回体（`{"error","code"}`）。
//
// 客户端自己报的失败原因走这里：「这次没做成，但原因要说清」，不是权限问题。
func writeRawConflict(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": msg,
		"code":  http.StatusConflict,
	})
}

// serveResult 处理 POST /api/browser/result：客户端交回一条命令的结果。
func serveResult(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxResultBody)
	var res Result
	if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if res.ID == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	if err := Default().Resolve(res); err != nil {
		// 不存在的 id、已过期、已经回答过，都是 404：重复提交不会执行两次。
		httpx.WriteLocalizedError(w, r, model.NotFound(err, err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
