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

// ServeAppVoiceJS 发出应用页面用的语音桥脚本。
//
// 与 ServeAppClientJS 同一类资源，必须**公开**：页面是 opaque origin（沙箱），
// 它加载自己目录里的脚本时请求不带 cookie，会被 `/api/apps/` 的鉴权挡成 401、
// 再被浏览器的 ORB 拦掉；表现是脚本加载失败，F9 在应用输入框里毫无反应。
// 这份脚本只做"父页面 ↔ iframe"的转发，没有秘密。
func ServeAppVoiceJS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	// 跟着二进制走、URL 没有指纹：升级后页面必须拿到新协议，不能长期缓存。
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(appclient.VoiceScript())
}
