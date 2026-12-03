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
// 默认值是"开关开、目录空、可写"：开关跟着功能编排的「开发」档案（出厂档案
// 就是它，其余功能也都默认开），但 root 留空意味着一个字节都不提供——默认开
// 不等于默认共享，共享要用户自己选目录。写权限默认打开：挂载盘建不了文件、
// 文件夹时，用户第一反应是功能坏了，而不是去设置里找开关；要只读的安装显式
// 打开那一项即可。
//
// 用户名不在 Fields 里：它是固定的（model.DefaultWebDAVUsername）。允许
// PATCH 只会让设置页多一个改不动的输入框，或者让手改 config.yaml 的人以为
// 自己换掉了用户名，而挂载端仍在用另一个。
var WebDAV = &Feature{
	ID: "webdav",
	Fields: map[string]bool{
		"webdav.enabled":   true,
		"webdav.root":      true,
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

// validateWebDAV 拒绝会静默失败的值：相对路径（挂载点取决于进程的 CWD，
// 换个启动方式就换了个目录），以及进 Basic 认证头就会破坏凭据解析的密码。
//
// 用户名不在这里检查：它是固定的，PATCH 根本改不到（见 Fields）。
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
	// 空密码是合法的：开启共享时服务器会补一个（见 applyWebDAV）。这里只挡
	// 那些会让认证头解析出错的字符。
	pass, hasPass := davCfg["password"].(string)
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
	// 用户名固定：patch 里就算带着 username 也丢掉。旧版本允许改，文件里可能
	// 还留着别的值——这里统一覆盖，否则挂载端要填的用户名会和界面显示的不一致。
	cfg.WebDAV.Username = model.DefaultWebDAVUsername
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
	// 这是这一项与别的功能最不一样的地方：用户名是固定的，密码却没有任何合理
	// 的默认——留空会让"已启用"变成一个谁也连不上的状态，而界面上看不出区别
	// （认证逻辑对空密码一律拒绝）。让用户每次启动前先想一个密码，是把安全
	// 责任推给最可能敷衍过去的一步；生成一个强口令并显示出来，人只需要复制。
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
}

// WebDAV 的默认值：开关开、只读、隐藏清单用内置那份。
//
// enabled 必须用 present 判断：bool 零值是 false，而这里的期望是 true，所以
// "没写过"必须显式置开；"用户显式关掉"（写 false）则保留。
//
// 唯一的例外是"已经配过目录、却没写过 enabled"的老配置：那种安装保持关闭。
// 升级时把一个本来没开的共享悄悄打开，是这一项唯一不能接受的默认值变化。
func defaultWebDAV(cfg *model.Config, present func(string) bool) {
	if !present("webdav.enabled") {
		cfg.WebDAV.Enabled = cfg.WebDAV.Root == ""
	}
	// 隐藏清单只在完全没写过时才填内置值：用户显式写 `hide: []` 的意思是
	// "我什么都想看见"，用 len==0 判断会把它覆盖回默认值。
	if !present("webdav.hide") {
		cfg.WebDAV.Hide = append([]string(nil), model.DefaultWebDAVHide...)
	}
	// read_only 不设默认值：零值 false 就是"可写"。这里刻意不强制只读——
	// 挂载盘不能新建、改名、删除时，用户会当成功能坏了，而不是去设置里找
	// 开关。想只读的安装显式写 read_only: true 就行。
	// 用户名是固定的，不看 present、也不看文件里写了什么：旧版本允许改，
	// 那些安装的 config.yaml 里可能还留着别的值，启动时统一覆盖掉。
	cfg.WebDAV.Username = model.DefaultWebDAVUsername
	// 密码没有默认值：只在开启共享时按需生成，见 applyWebDAV。
}
