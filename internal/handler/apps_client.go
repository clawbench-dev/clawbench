package handler

import (
	"net/http"

	"clawbench/internal/handler/appclient"
)

// ServeAppClientJS 发出应用页面用的客户端脚本。
//
// 脚本本体是 `sdk/js/client.js`（npm 包 `clawbench-app-sdk`），平台内置一份副本
// 供 `go:embed` 使用（见 internal/handler/appclient）。它必须是**公开**资源：
// 页面是 opaque origin（沙箱），加载脚本时不一定带 cookie；这段脚本只是"把请求
// 交给父页面"的协议代码，没有秘密。走鉴权会导致脚本 401、页面里所有能力静默失效。
func ServeAppClientJS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	// 这段脚本跟着二进制走，URL 里没有指纹，所以不让中间层长期缓存：升级后
	// 页面必须拿到新协议，否则新旧两端对不上。
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(appclient.Script())
}
