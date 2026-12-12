package confirm

import (
	"encoding/json"
	"net/http"

	"clawbench/internal/model"
)

// ConfirmRequest 是 POST /api/mcp/confirm 的请求体。
type ConfirmRequest struct {
	ID    string `json:"id"`
	Allow bool   `json:"allow"`
}

// Handler 处理用户的确认回答。
//
// 鉴权是**浏览器登录态**，由路由表统一套 middleware.Auth：这个接口是人在界面上
// 点按钮发起的（fetch 带 same-origin cookie），不是工具进程发的，所以不接受
// MCP 令牌。反过来，浏览器没有 MCP 令牌，拿这里当「放行」的入口也做不到——
// 中间件只对持有令牌的工具请求要求确认。
func Handler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		model.WriteError(w, model.NewAppError(http.StatusMethodNotAllowed, "method not allowed", nil))
		return
	}

	var req ConfirmRequest
	decodeErr := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req)
	if decodeErr != nil || req.ID == "" {
		model.WriteError(w, model.NewAppError(http.StatusBadRequest, "invalid request body", decodeErr))
		return
	}

	// Resolve 不按令牌区分：能走到这里的人已经是登录用户（Auth 中间件），
	// 而等待中的确认本来就属于「当前这个人的界面」。
	if err := defaultBroker.ResolveByUser(req.ID, req.Allow); err != nil {
		// 不存在的 id、已过期、已经回答过，都是 404：重复点击不会执行两次。
		model.WriteError(w, model.NotFound(err, err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}
