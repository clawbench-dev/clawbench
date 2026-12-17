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
	// 认领 / 放弃 / 暂停 / 状态：浏览器里的人在界面上点的（登录态）。
	m.Auth("/api/browser/claim", serveClaim)
	m.Auth("/api/browser/release", serveRelease)
	m.Auth("/api/browser/control", serveControl)
	m.Auth("/api/browser/state", serveState)
	// 执行一条命令：MCP 子进程（带 MCP 令牌）调，阻塞到有结果或超时。
	m.Auth("/api/browser/exec", serveExec)
	// 交回结果：浏览器页签执行完自己 POST 回来（登录态）。
	m.Auth("/api/browser/result", serveResult)
}

type claimRequest struct {
	ClientID string `json:"client_id"`
}

// serveClaim 处理 POST /api/browser/claim：认领（或接管）浏览器。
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
	Default().Claim(req.ClientID)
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

type controlRequest struct {
	// Paused：true = 用户点了「暂停 AI 操作」。
	Paused *bool `json:"paused"`
}

// serveControl 处理 POST /api/browser/control：暂停 / 恢复 AI 操作。
func serveControl(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req controlRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if req.Paused == nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	Default().SetPaused(*req.Paused)
	owner, paused := Default().State()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"owner": owner, "paused": paused})
}

// serveState 处理 GET /api/browser/state：谁在认领、AI 是否被暂停。
func serveState(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	owner, paused := Default().State()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"owner": owner, "paused": paused})
}

type execRequest struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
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
	res, err := Default().Exec(r.Context(), req.Name, req.Args)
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
// 离线 / 暂停 / 超时都是 409（「这次没做成，可以再试或换个做法」），不是
// 403：403 会被模型读成「我没权限」，于是它不再尝试，用户也看不到该做的
// 那一步（去开页签）。与 internal/confirm 的分派同一条理由。
func writeExecError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrPaused):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserPaused")
	case errors.Is(err, ErrNoOwner):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserNoClient")
	case errors.Is(err, ErrTimeout):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserTimeout")
	case errors.Is(err, ErrShuttingDown):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "BrowserShuttingDown")
	default:
		// 客户端自己报的失败原因：原样转达，别吞掉（那是唯一能说明
		// 「页面里到底哪一步不对」的信息）。
		slog.Info("browser: 客户端执行失败", "err", err.Error())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": err.Error(),
			"code":  http.StatusConflict,
		})
	}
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
