package config

import (
	"crypto/rand"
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

// webdavPasswordAlphabet 是自动生成密码用的字符集。
//
// 刻意去掉了 0/O、1/l/I 这三组形近字符：这个密码要被人从屏幕上抄进访达或
// 资源管理器的输入框，抄错一位就是一次 401，而界面上看不出是抄错了还是配错
// 了。去重后仍有 32 个字符。
const webdavPasswordAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// webdavAutoPasswordLen 是自动生成密码的长度。24 个 32 进制字符约 120 位
// 熵，远超暴力破解可行的范围；Basic 认证每次请求都要比，长度也不该太夸张。
const webdavAutoPasswordLen = 24

// generateWebDAVPassword 生成一个随机密码。
//
// 用 crypto/rand：这是要挂到网络上、扛在线猜测的口令，math/rand 的默认种子
// 可预测。rand.Read 出错只在系统熵源坏掉时发生，那种情况下宁可让保存失败—
// 静默写一个可预测的密码比拒绝保存危险得多。
func generateWebDAVPassword() (string, error) {
	buf := make([]byte, webdavAutoPasswordLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate webdav password: %w", err)
	}
	out := make([]byte, webdavAutoPasswordLen)
	for i, b := range buf {
		// 取模偏差可以忽略（256 % 32 == 0，这个字符集正好整除），仍写成取模
		// 以保持与字符集长度解耦。
		out[i] = webdavPasswordAlphabet[int(b)%len(webdavPasswordAlphabet)]
	}
	return string(out), nil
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
		// 用户自己填了密码，就再也不是"服务器生成的"：设置页要回到密码输入框，
		// 而不是继续把值明文摊在屏幕上。
		cfg.WebDAV.PasswordAuto = false
	}
	if v, ok := davMap["read_only"].(bool); ok {
		cfg.WebDAV.ReadOnly = v
	}
	if v, ok := davMap["hide"]; ok {
		if names := parseHideForApply(v); names != nil {
			cfg.WebDAV.Hide = names
		}
	}

	// 开启共享而密码为空时补一个。
	//
	// 这是这一项与别的功能最不一样的地方：用户名有默认值（clawbench），密码
	// 却没有任何合理的默认——留空会让"已启用"变成一个谁也连不上的状态，而
	// 界面上看不出区别（认证逻辑对空密码一律拒绝）。让用户每次启动前先想一个
	// 密码，是把安全责任推给最可能敷衍过去的一步；生成一个强口令并显示出来，
	// 人只需要复制。
	//
	// 只在 enabled 为 true 时生成：关着的时候生成等于凭空往 config.yaml 里写
	// 一个秘密，而它此刻没有任何用处。
	if !cfg.WebDAV.Enabled || cfg.WebDAV.Password != "" {
		return
	}
	generated, err := generateWebDAVPassword()
	if err != nil {
		// 校验阶段已经过了，这里没有返回错误的通道；生成失败就保持空密码。
		// 空密码的安全后果是"仍然连不上"（认证对空密码一律拒绝），这是安全的
		// 失败方向，比写一个可预测的密码好。
		return
	}
	cfg.WebDAV.Password = generated
	cfg.WebDAV.PasswordAuto = true
	// 用户名同样补一个默认值：只有密码没有用户名一样连不上。
	if strings.TrimSpace(cfg.WebDAV.Username) == "" {
		cfg.WebDAV.Username = model.DefaultWebDAVUsername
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
	// 用户名有默认值（clawbench），密码没有：密码只在开启共享时按需生成，
	// 见 applyWebDAV。这里补用户名，免得挂载时还要先去查一个默认值。
	if !present("webdav.username") && cfg.WebDAV.Username == "" {
		cfg.WebDAV.Username = model.DefaultWebDAVUsername
	}
}
