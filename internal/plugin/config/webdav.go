package config

import (
	"fmt"
	"path/filepath"
	"strings"

	"clawbench/internal/model"
)

// WebDAV 的配置声明。
//
// 默认值全部指向"关闭"，与其他功能相反：这一项开放的是服务器自己的文件
// 系统，没写过这段配置的安装必须什么都不提供。所以这里三个默认值分别是
// enabled=false、root 留空、read_only=true。
var WebDAV = &Feature{
	ID: "webdav",
	Fields: map[string]bool{
		"webdav.enabled":   true,
		"webdav.root":      true,
		"webdav.username":  true,
		"webdav.password":  true,
		"webdav.read_only": true,
		"webdav.hide":      true,
	},
	Validate: validateWebDAV,
	Defaults: defaultWebDAV,
	Apply:    applyWebDAV,
}

// validateWebDAV 拒绝两种会静默失败的值：相对路径（挂载点取决于进程的
// CWD，换个启动方式就换了个目录）和半套凭据（只有用户名没有密码时每个
// 请求都会被拒，界面上却显示"已启用"）。
func validateWebDAV(patch map[string]any) error {
	davCfg, ok := patch["webdav"].(map[string]any)
	if !ok {
		return nil
	}
	if v, ok := davCfg["root"].(string); ok && strings.TrimSpace(v) != "" {
		if !filepath.IsAbs(v) {
			return fmt.Errorf("webdav.root must be an absolute path")
		}
	}
	// 只有在同一份 patch 里同时给了两半时才做配对检查。单独改用户名（密码
	// 沿用已存的值）是合法操作——这里看不到已存的那一半，据此报错会把正常的
	// "改个用户名"变成保存失败。
	user, hasUser := davCfg["username"].(string)
	pass, hasPass := davCfg["password"].(string)
	if hasUser && hasPass && (strings.TrimSpace(user) == "") != (pass == "") {
		return fmt.Errorf("webdav.username and webdav.password must be set together")
	}
	// 密码进 Basic 认证头，含换行或冒号会让凭据解析出错。
	if hasPass && strings.ContainsAny(pass, "\r\n:") {
		return fmt.Errorf("webdav.password must not contain ':' or line breaks")
	}
	if hasHide, ok := davCfg["hide"]; ok {
		names, err := normalizeHideList(hasHide)
		if err != nil {
			return err
		}
		if err := validateHideNames(names); err != nil {
			return err
		}
	}
	return nil
}

// normalizeHideList 接受两种形状：YAML 里的真实列表，和设置页提交的逗号
// 分隔字符串。
//
// 两种都要支持，因为这两个写入口都是公开的：设置页只有一个文本框，而手写
// config.yaml 的人应该能写 `hide: [.git, node_modules]`。只支持其中一种，
// 另一种就会静默失效——隐藏清单失效等于把 .env 公开出去。
func normalizeHideList(raw any) ([]string, error) {
	switch v := raw.(type) {
	case string:
		parts := strings.Split(v, ",")
		names := make([]string, 0, len(parts))
		for _, part := range parts {
			if name := strings.TrimSpace(part); name != "" {
				names = append(names, name)
			}
		}
		return names, nil
	case []any:
		names := make([]string, 0, len(v))
		for _, item := range v {
			name, isString := item.(string)
			if !isString || strings.TrimSpace(name) == "" {
				return nil, fmt.Errorf("webdav.hide must not contain empty names")
			}
			names = append(names, strings.TrimSpace(name))
		}
		return names, nil
	case []string:
		return v, nil
	}
	return nil, fmt.Errorf("webdav.hide must be a list of names or a comma-separated string")
}

// validateHideNames 拒绝带分隔符的条目：隐藏清单按路径分量匹配，`sub/.env`
// 这种写法永远匹配不上——用户以为隐藏了一个路径，实际什么都没隐藏。
func validateHideNames(names []string) error {
	for _, name := range names {
		if strings.ContainsAny(name, `/\`) {
			return fmt.Errorf("webdav.hide entries are names, not paths: %q", name)
		}
	}
	return nil
}

// parseHideForApply 与 normalizeHideList 同义，但在 Apply 阶段调用：那里
// 校验已经跑过，错误可以直接忽略（非法值上一步已经被拒）。
func parseHideForApply(raw any) []string {
	names, err := normalizeHideList(raw)
	if err != nil {
		return nil
	}
	return names
}

func applyWebDAV(cfg *model.Config, patch map[string]any) {
	davMap, ok := patch["webdav"].(map[string]any)
	if !ok {
		return
	}
	if v, ok := davMap["enabled"].(bool); ok {
		cfg.WebDAV.Enabled = v
	}
	if v, ok := davMap["root"].(string); ok {
		cfg.WebDAV.Root = v
	}
	if v, ok := davMap["username"].(string); ok {
		cfg.WebDAV.Username = v
	}
	if v, ok := davMap["password"].(string); ok {
		cfg.WebDAV.Password = v
	}
	if v, ok := davMap["read_only"].(bool); ok {
		cfg.WebDAV.ReadOnly = v
	}
	if v, ok := davMap["hide"]; ok {
		if names := parseHideForApply(v); names != nil {
			cfg.WebDAV.Hide = names
		}
	}
}

// WebDAV 的默认值：整段关闭，只读，隐藏清单用内置那份。
//
// enabled 必须用 present 判断：bool 零值是 false，这里恰好与期望一致，但
// "没写过"和"用户显式关掉"在以后加"缺键即开"的迁移时是两件事，所以照
// 其他功能的口径一律走 present。
func defaultWebDAV(cfg *model.Config, present func(string) bool) {
	if !present("webdav.enabled") {
		cfg.WebDAV.Enabled = false
	}
	// 隐藏清单只在完全没写过时才填内置值：用户显式写 `hide: []` 的意思是
	// "我什么都想看见"，用 len==0 判断会把它覆盖回默认值。
	if !present("webdav.hide") {
		cfg.WebDAV.Hide = append([]string(nil), model.DefaultWebDAVHide...)
	}
	if !present("webdav.read_only") {
		cfg.WebDAV.ReadOnly = true
	}
}
