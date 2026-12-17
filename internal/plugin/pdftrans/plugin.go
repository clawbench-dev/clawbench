// Package pdftrans 是 PDF 译文功能的插件声明。
//
// 功能本身很轻：一个入口（文件头的翻译按钮）+ 一栏译文 + 一个抽段落的
// 接口。它做成插件只为一件事——**有一个总开关可以关掉**，按
// docs/plugin-dev/ 的规矩走。
package pdftrans

import (
	"clawbench/internal/model"
	"clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
)

// PluginID 同时是 /api/features 的键、config.yaml 的段名和 i18n 错误键前缀。
const PluginID = "pdftrans"

// Register 把 PDF 译文功能登记进注册表。
//
// DefaultOn 是 true：这个功能只是"多一个看译文的入口"，默认开着才不会让
// 用户找半天；关掉是用户明确的选择。真正的默认值由
// internal/plugin/config/pdftrans.go 的 Defaults 落到 config 上。
func Register() {
	plugins.Register(&plugins.Plugin{
		ID:        PluginID,
		Section:   PluginID,
		Enabled:   func() bool { return model.ConfigInstance.PdfTrans.Enabled },
		DefaultOn: true,
		// 两个接口都挂在这个前缀下，于是"关掉功能"自动意味着它们不可达。
		APIPrefixes:    []string{"/api/fs/pdf-text", "/api/fs/pdf-page-text"},
		DisabledMsgKey: "PdfTransDisabled",
		MountRoutes:    MountRoutes,
		ConfigFields:   config.Fields(PluginID),
	})
}
