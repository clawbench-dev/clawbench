// Package browser 是客户端内嵌浏览器功能的服务端插件声明。
//
// 按 docs/plugin-dev 的规矩：插件自己声明开关、前缀、路由，删掉这个目录就
// 等于删掉这个功能（服务端那一半）。浏览器本身在桌面客户端里，见
// docs/plans/2026-12-17-client-browser-design.md。
package browser

import (
	"clawbench/internal/model"
	cfg "clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
)

// PluginID 同时是 /api/features 的键、config.yaml 的段名、前端页签 id 和
// i18n 错误键前缀。
const PluginID = "browser"

// Register 把浏览器功能登记进注册表。
//
// DefaultOn 为 true：功能编排的出厂档案是「开发 = 全部开启」，其余功能也都
// 默认开。真正的默认值由 internal/plugin/config/browser.go 的 Defaults 落到
// config 上（缺键当开）。
func Register() {
	plugins.Register(&plugins.Plugin{
		ID:             PluginID,
		Section:        PluginID,
		Enabled:        func() bool { return model.ConfigInstance.Browser.Enabled },
		DefaultOn:      true,
		APIPrefixes:    []string{"/api/browser/"},
		DisabledMsgKey: "BrowserDisabled",
		MountRoutes:    MountRoutes,
		ConfigFields:   cfg.Fields(PluginID),
	})
}
