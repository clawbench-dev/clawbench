package config

import "clawbench/internal/model"

// Browser 的配置声明。
//
// 只有一个字段：浏览器本身跑在桌面客户端里，服务端只做中转，没有任何
// 可调的参数；唯一的问题是「这个功能在不在」。
var Browser = &Feature{
	ID: "browser",
	Fields: map[string]bool{
		"browser.enabled": true,
	},
	Validate: validateBrowser,
	Defaults: defaultBrowser,
	Apply:    applyBrowser,
}

// validateBrowser — 只有一个布尔，没有额外约束。
func validateBrowser(patch map[string]any) error {
	return nil
}

// defaultBrowser 把「缺键当开」落到配置上。
//
// 必须用 present 判断存在性，不能看零值：Go 的 bool 零值是 false，直接判断
// 会把「用户没写」读成「用户关了」——老用户升级一次，页签就悄悄消失了。
// 写了 false 才是真的关，那种情况保留。
func defaultBrowser(cfg *model.Config, present func(string) bool) {
	if !present("browser.enabled") {
		cfg.Browser.Enabled = true
	}
}

// applyBrowser 把一次 PATCH 写进配置。校验已经跑过，这里只做赋值。
func applyBrowser(cfg *model.Config, patch map[string]any) {
	sec, ok := section(patch, "browser")
	if !ok {
		return
	}
	if v, ok := sec["enabled"].(bool); ok {
		cfg.Browser.Enabled = v
	}
}
