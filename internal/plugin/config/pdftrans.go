package config

import "clawbench/internal/model"

// PdfTrans 的配置声明。
//
// 只有一个字段：这个功能没有可调的参数，唯一的问题是"入口在不在"。
var PdfTrans = &Feature{
	ID: "pdftrans",
	Fields: map[string]bool{
		"pdftrans.enabled": true,
	},
	Validate: validatePdfTrans,
	Defaults: defaultPdfTrans,
	Apply:    applyPdfTrans,
}

// validatePdfTrans — 只有一个布尔，没有额外约束。
func validatePdfTrans(patch map[string]any) error {
	return nil
}

// defaultPdfTrans 把「缺键当开」落到配置上。
//
// 必须用 present 判断存在性，不能看零值：Go 的 bool 零值是 false，直接判断
// 会把「用户没写」读成「用户关了」——老用户升级一次，功能入口就悄悄消失了。
// 写了 false 才是真的关，那种情况保留。
//
// 与 webdav 的 defaultWebDAV 是同一套写法（那一处有更长的说明）。
func defaultPdfTrans(cfg *model.Config, present func(string) bool) {
	if !present("pdftrans.enabled") {
		cfg.PdfTrans.Enabled = true
	}
}

// applyPdfTrans 把一次 PATCH 写进配置。校验已经跑过，这里只做赋值。
func applyPdfTrans(cfg *model.Config, patch map[string]any) {
	sec, ok := section(patch, "pdftrans")
	if !ok {
		return
	}
	if v, ok := sec["enabled"].(bool); ok {
		cfg.PdfTrans.Enabled = v
	}
}
