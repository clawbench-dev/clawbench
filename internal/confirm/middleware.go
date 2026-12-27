package confirm

import (
	"errors"
	"log/slog"
	"net/http"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
)

// 确认结果返回给调用方的 HTTP 状态。
//
// 403 是「用户说不行」，前端与模型都把它当拒绝；其余（离线、超时、取消、
// 归不到会话）用 409：不是权限问题，是「这次没确认成，可以再试」，模型据此
// 决定是否重新发起，而不是以为自己没权限。
const (
	statusDenied       = http.StatusForbidden
	statusNotConfirmed = http.StatusConflict
)

// Guard 是需确认动作的执行前确认。
//
// 挂在**中间件**这一层而不是各个 handler 里：清单只有一份（rules.go），
// 删了哪个工具都不可能忘掉拦。只对 MCP 子进程发起、且未登录的请求生效——
//
//   - 网页上真人自己点删除，不需要再问一遍自己；
//   - 未配置密码的部署里所有人都算「已登录」，若按 IsAuthenticated 判断，
//     危险动作会全部直接放行，等于这道闸在这类部署里不存在。
//
// 三值分派（见 middleware.ClassifyMCPToken）：没带令牌=真浏览器放行；
// 带且校验通过=推确认；带了但校验不过=直接拒绝，绝不当浏览器放行。
//
// 其余请求原样放行，不碰请求体、不加延迟。
func Guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := middleware.ClassifyMCPToken(r)
		if auth == middleware.MCPAuthAttemptedInvalid {
			// 带了令牌却校验不过：要么值错、要么 Origin 不对、要么主进程根本没
			// 配好令牌。这类请求一律拒绝——危险动作的闸不能因此失效，更不能
			// 当成浏览器放行。
			slog.Warn("mcp confirm: 令牌校验失败，拒绝", "path", r.URL.Path, "method", r.Method)
			model.WriteError(w, model.NewAppError(http.StatusUnauthorized, "MCP 令牌无效", nil))
			return
		}

		rule, needsConfirm := Match(r.Method, r.URL.Path)
		if !needsConfirm || auth != middleware.MCPAuthValid {
			next.ServeHTTP(w, r)
			return
		}

		detail := Describe(rule, r)
		if detail == "" {
			// 至少让用户知道动的是哪个路径，不能只有「某个操作」。
			detail = r.Method + " " + r.URL.Path
		}
		sessionID, why := ResolveSession(r)
		if sessionID == "" {
			// 归不到会话就不弹卡、不放行：猜错会把确认弹进别人的会话里，
			// 静默放行等于闸没了，静默拒绝不告诉模型等于让它反复重试。
			slog.Warn("needs confirm: cannot attribute the request to a session",
				"path", r.URL.Path, "method", r.Method, "why", why)
			model.WriteError(w, model.NewAppError(statusNotConfirmed, "操作未执行："+ErrUnattributed.Error(), ErrUnattributed))
			return
		}

		// 无人值守：没人守着，确认卡弹出来也不会有人点。直接拒绝，不弹卡、
		// 不占着这张卡等 2 分钟——模型拿到 409 后按「无人值守」的提示词自己往下走。
		if sessionUnattended(sessionID) {
			slog.Info("needs confirm: unattended session, refusing without asking",
				"path", r.URL.Path, "method", r.Method, "session", sessionID)
			model.WriteError(w, model.NewAppError(statusDenied,
				"操作未执行："+ErrUnattended.Error(), ErrUnattended))
			return
		}

		// tool 填 URL 路径：MCP 工具名在这个进程里看不到（工具在 MCP 子进程里），
		// 路径是主进程唯一确定的东西，也不会误导用户。
		err := defaultBroker.Request(r.Context(), sessionID, r.URL.Path, rule.Title, detail)
		if err == nil {
			slog.Info("needs confirm: user allowed", "path", r.URL.Path, "method", r.Method, "session", sessionID)
			next.ServeHTTP(w, r)
			return
		}

		slog.Info("needs confirm: not confirmed", "path", r.URL.Path, "method", r.Method,
			"session", sessionID, "err", err.Error())
		code := statusNotConfirmed
		if errors.Is(err, ErrDenied) {
			code = statusDenied
		}
		model.WriteError(w, model.NewAppError(code, "操作未执行："+err.Error(), err))
	}
}
