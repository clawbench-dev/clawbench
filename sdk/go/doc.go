// Package app 是给「带后台的 ClawBench 应用」用的 Go SDK。
//
// 一个带后台的应用就是一个普通的 HTTP 服务：平台负责起停它、分配端口、在前面
// 套一层转发。它和平台之间只有三件事：
//
//  1. 启动时从环境变量拿到端口和私有目录（Port / Workspace）；
//  2. 每个进来的请求都带着平台注入的头（应用 id、作用域令牌、平台地址、项目）；
//  3. 应用想用平台能力时，用这些头回调平台（Client）。
//
// 这个包把第 1 和第 3 件事收成函数，第 2 件事收成 FromRequest：
//
//	func handleAsk(w http.ResponseWriter, r *http.Request) {
//	    client, err := app.FromRequest(r)
//	    if err != nil { ... }
//	    var out struct{ Text string `json:"text"` }
//	    err = client.Call(r.Context(), http.MethodPost, "/api/apps/_ask",
//	        map[string]any{"prompt": "用一句话总结这段文字"}, &out)
//	    ...
//	}
//
// 令牌是**应用级**的，不是用户登录态：它只说明"哪个应用在调"，能做什么由应用的
// 清单（manifest.json）决定。所以应用拿不到用户的任何凭证。
package app
