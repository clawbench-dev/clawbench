package webdav

import (
	"encoding/json"
	"net/http"
	"strings"

	"clawbench/internal/plugins"
)

// MountWebDAVRoutes 挂载 WebDAV 的两类入口。
//
// 由 plugins 注册表驱动：handler.RegisterRoutes 构造好 Mount 之后遍历
// plugins.All()，调到本函数（见 handler/mount_builtin.go）。
//
// /dav/ 必须走 Public：WebDAV 客户端（Finder、资源管理器、手机 App）不会带
// 本应用的会话 Cookie，鉴权由 handler 自己的 Basic 认证完成。它的保护不是
// 少了一层，而是换了一套——功能门控仍在外层，开关关着时请求到不了它。
func MountWebDAVRoutes(m plugins.Mount) {
	m.Public(davPrefix, handler)
	// 状态接口需要登录（它是设置页用的），且在功能关着时也要能读——设置页
	// 要显示"现在共享的是哪个目录"，才能在用户打开开关前提醒他。
	m.Auth("/api/webdav/status", serveStatus)
}

// statusResponse 是 GET /api/webdav/status 的形状。
type statusResponse struct {
	// Enabled 是功能开关，与 /api/features 的 webdav 一致，这里是给只在
	// 设置页上下文里工作的组件用的。
	Enabled bool `json:"enabled"`
	// Root 是当前生效的共享目录；空表示没配（此时即使开了开关也什么都不提供）。
	Root string `json:"root"`
	// ReadOnly 表示写操作是否被拒。
	ReadOnly bool `json:"read_only"`
	// URLPath 是挂载用的地址，前端把它拼上 origin 显示给用户。
	URLPath string `json:"url_path"`
	// Username 是当前生效的用户名。固定为 clawbench，设置页只展示不编辑。
	Username string `json:"username"`
	// Password 是当前生效的密码，明文返回。
	//
	// 为什么肯把明文发出去：设置页的用途就是"把地址、用户名、密码抄进访达 /
	// 资源管理器"，而用户自己设的密码如果永远看不见，下次挂载时只能靠记忆或
	// 重设——这块共享的密码本来就以明文存在 config.yaml 里（Basic 认证需要
	// 原值，哈希没法发给客户端）。这条路由要登录，与设置页能读到别的服务端
	// 密码是同一层信任。
	Password string `json:"password"`
	// PasswordAuto 表示这个密码是服务器在开启共享时生成的，而不是用户自己
	// 设的。界面只拿它显示一个来源标签。
	PasswordAuto bool `json:"password_auto"`
	// HasPassword 表示密码是否非空。为空时任何请求都会被拒，界面上要能看出
	// "开了但连不上"。
	HasPassword bool `json:"has_password"`
}

func serveStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := current()
	resp := statusResponse{
		Enabled:      cfg.Enabled,
		Root:         WebDAVRoot(),
		ReadOnly:     cfg.ReadOnly,
		URLPath:      davPrefix,
		Username:     cfg.Username,
		Password:     cfg.Password,
		PasswordAuto: cfg.PasswordAuto,
		HasPassword:  strings.TrimSpace(cfg.Username) != "" && cfg.Password != "",
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeDAVError 用最简的纯文本回错误：WebDAV 客户端不解析 JSON，它们只看
// 状态码，回 HTML 或 JSON 只会让 Finder 显示一坨无意义的内容。
func writeDAVError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(msg + "\n"))
}
