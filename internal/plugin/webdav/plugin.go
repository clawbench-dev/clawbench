// Package webdav 把服务器上的一个目录以 WebDAV 协议开放出去，让 Finder /
// 资源管理器 / 手机文件管理器挂载成网络盘。
//
// 它是本仓库里唯一一个"把服务器自己的文件系统递到外部"的功能，所以三件事
// 与别的插件相反：
//
//   - 缺键默认开、但默认不共享：开关与功能编排的「开发」档案一致（其余功能
//     也都默认开），而 root 为空时 handler 直接 403、密码为空时所有请求 401，
//     所以"开着"在用户选目录之前什么都不提供。
//   - root 为空不等于根目录：空字符串表示"没配"，不是 "/"。
//   - 认证不用登录密码：那是全应用共享的一个密码，且只以内存哈希存在
//     （model.PasswordHash），服务一重启它就没了——挂载会毫无征兆地开始
//     报 401。这里用插件自己的一套凭据，存在 config.yaml 里。
package webdav

import (
	"crypto/subtle"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"clawbench/internal/model"
	cfg "clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
)

// PluginID 同时也是前端页面 id、/api/features 的键和 i18n 错误键前缀。
const PluginID = "webdav"

// Register 把 WebDAV 功能登记进注册表。
func Register() {
	plugins.Register(&plugins.Plugin{
		ID:        PluginID,
		Section:   PluginID,
		Enabled:   func() bool { return model.ConfigInstance.WebDAV.Enabled },
		DefaultOn: true,
		// 设置接口归本插件，这样功能关着时保存它自己的配置也会被拦；
		// 放行的只有那一条只读的"现在共享到哪里"。
		APIPrefixes:    []string{"/dav/", "/api/webdav/"},
		MountRoutes:    MountWebDAVRoutes,
		DisabledMsgKey: "WebDAVDisabled",
		GateExempt:     []string{"GET /api/webdav/status"},
		ConfigFields:   cfg.WebDAV.Fields,
	})
}

// current 返回实时配置。热更新会在运行期改它，所以每次请求都重新读，
// 不缓存启动快照。
func current() model.WebDAVConfig {
	// 零值即"全关 + 只读"，与没配置时的期望一致，所以不需要额外判空。
	return model.ConfigInstance.WebDAV
}

// configuredRoot 返回规范化后的共享根目录；空字符串表示没配。
func configuredRoot(cfg model.WebDAVConfig) string {
	root := strings.TrimSpace(cfg.Root)
	if root == "" {
		return ""
	}
	// 先清掉 ".." 和多余分隔符，再要求绝对路径：相对路径的落点取决于进程
	// 的 CWD，换个启动方式就换了个目录，那种"共享的东西悄悄变了"最难查。
	cleaned := filepath.Clean(root)
	if !filepath.IsAbs(cleaned) {
		return ""
	}
	return cleaned
}

// hiddenNames 返回当前生效的隐藏清单（按路径分量匹配）。
func hiddenNames(cfg model.WebDAVConfig) map[string]bool {
	names := cfg.Hide
	// 显式配成空清单 = "我什么都想看见"；没配过时 applyDefaults 已经填了
	// 内置清单，所以这里不再补默认值，只负责去空。
	out := make(map[string]bool, len(names))
	for _, name := range names {
		if name != "" {
			out[strings.ToLower(name)] = true
		}
	}
	return out
}

// isHiddenPath 判断一个已规范化的（斜杠分隔、无前导斜杠）相对路径是否碰到
// 隐藏清单里的名字。目录名本身也算——`config/` 一旦出现在路径里，它下面
// 所有文件都不可达。
func isHiddenPath(rel string, hidden map[string]bool) bool {
	if len(hidden) == 0 || rel == "" {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part != "" && hidden[strings.ToLower(part)] {
			return true
		}
	}
	return false
}

// cleanRequestPath 把 WebDAV 请求里那条路径规范成"相对共享根"的形式。
//
// webdav.Handler 已经把 r.URL.Path 处理过（StripPrefix + path.Clean），这里
// 只做防御：任何解析后仍向上跳的路径一律判为非法，绝不交给文件系统。
func cleanRequestPath(p string) (string, bool) {
	if p == "" || p == "/" {
		return "", true
	}
	cleaned := path.Clean("/" + strings.TrimPrefix(p, "/"))
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		return "", true
	}
	// path.Clean 之后还带 ".." 只可能来自 "..%2f" 这类编码绕过。
	for _, part := range strings.Split(rel, "/") {
		if part == ".." {
			return "", false
		}
	}
	return rel, true
}

// readOnlyAllowed 判断方法在只读模式下是否放行。
//
// 放行的只有读语义的那些：PROPFIND / GET / HEAD / OPTIONS（挂载时探测用）。
// PROPPATCH 不在名单里——它改的是元数据，但客户端拿它改文件时间戳，那仍然
// 是写。
func readOnlyAllowed(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND":
		return true
	}
	return false
}

// authorized 校验请求带来的 Basic 认证凭据。
//
// 用户名固定为 model.DefaultWebDAVUsername（配置里没有这一项）；密码为空
// 即拒绝：半套凭据的配置界面看起来"已启用"，但任何都进不来。
func authorized(r *http.Request, cfg model.WebDAVConfig) bool {
	if cfg.Password == "" {
		return false
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		return false
	}
	// 常量时间比较：WebDAV 挂在公网上时，普通比较会把长度和前缀泄漏给
	// 计时攻击。
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(model.DefaultWebDAVUsername)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(cfg.Password)) == 1
	return userOK && passOK
}

// WebDAVRoot 返回当前生效的共享根目录；空字符串表示没配。
//
// 导出给状态接口用，也让"开了开关但 root 是空"这种配置在界面上能被说清楚：
// 那时功能算开着，但一个字节都不会提供。
func WebDAVRoot() string {
	return configuredRoot(current())
}
