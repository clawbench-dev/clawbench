package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// 没写过 webdav 段的安装：开关跟着功能编排的「开发」档案默认开，但目录为空、
// 隐藏清单是内置那份——默认开不等于默认共享（root 空时 handler 直接 403）。
// 写权限默认打开：挂载盘不能新建/改名/删除时，用户会当成功能坏了。
func TestDefaultWebDAV_EnabledButNotSharing(t *testing.T) {
	var cfg model.Config
	defaultWebDAV(&cfg, func(string) bool { return false })

	assert.True(t, cfg.WebDAV.Enabled, "webdav must default to ON, matching the developer profile")
	assert.False(t, cfg.WebDAV.ReadOnly, "webdav must default to writable")
	assert.Empty(t, cfg.WebDAV.Root, "root must default to empty (unconfigured)")
	// 用户名有默认值、密码没有：密码是秘密，不该凭空出现在一个还没选目录的
	// 安装里；它只在开启共享时按需生成（见 TestApplyWebDAV_Generates...）。
	assert.Equal(t, model.DefaultWebDAVUsername, cfg.WebDAV.Username)
	assert.Empty(t, cfg.WebDAV.Password, "a password must not exist until sharing is enabled")
	assert.Equal(t, model.DefaultWebDAVHide, cfg.WebDAV.Hide)
}

// 已经配过目录、却没写过 enabled 的老配置保持关闭：升级不能把一个本来没开的
// 共享悄悄打开。
func TestDefaultWebDAV_ConfiguredRootStaysOffWithoutSwitch(t *testing.T) {
	cfg := model.Config{WebDAV: model.WebDAVConfig{Root: "/srv/share"}}
	defaultWebDAV(&cfg, func(key string) bool { return key == "webdav.root" })

	assert.False(t, cfg.WebDAV.Enabled, "a configured-but-never-enabled share must stay off")
	assert.Equal(t, "/srv/share", cfg.WebDAV.Root)
}

// 文件里显式写了 enabled: false 就是用户关掉了，不能被默认值翻回开。
func TestDefaultWebDAV_ExplicitFalseIsHonoured(t *testing.T) {
	var cfg model.Config
	defaultWebDAV(&cfg, func(key string) bool { return key == "webdav.enabled" })

	assert.False(t, cfg.WebDAV.Enabled)
}

// 用户显式写了 hide: [] 就是"什么都想看见"，不能被默认值覆盖回去。
func TestDefaultWebDAV_ExplicitEmptyHideIsHonoured(t *testing.T) {
	var cfg model.Config
	present := map[string]bool{"webdav.hide": true}
	defaultWebDAV(&cfg, func(key string) bool { return present[key] })

	assert.Empty(t, cfg.WebDAV.Hide, "an explicit empty hide list must survive")
}

// 显式写了 read_only: true 的安装必须保持只读。默认值改成可写之后，这条是
// 唯一挡住"默认函数把用户的选择翻掉"的守卫。
func TestDefaultWebDAV_ExplicitReadOnlyIsHonoured(t *testing.T) {
	cfg := model.Config{WebDAV: model.WebDAVConfig{ReadOnly: true}}
	defaultWebDAV(&cfg, func(key string) bool { return key == "webdav.read_only" })

	assert.True(t, cfg.WebDAV.ReadOnly, "an explicit read-only share must stay read-only")
}

func TestApplyWebDAV(t *testing.T) {
	var cfg model.Config
	applyWebDAV(&cfg, map[string]any{
		"webdav": map[string]any{
			"enabled":   true,
			"root":      "/srv/share",
			"password":  "pw",
			"read_only": false,
			"hide":      []any{".env", "secrets"},
		},
	})

	assert.True(t, cfg.WebDAV.Enabled)
	assert.Equal(t, "/srv/share", cfg.WebDAV.Root)
	assert.Equal(t, "pw", cfg.WebDAV.Password)
	assert.False(t, cfg.WebDAV.ReadOnly)
	assert.Equal(t, []string{".env", "secrets"}, cfg.WebDAV.Hide)
}

// 用户名是固定的：即使 patch 里带着（旧客户端、手改的 config.yaml），也一律
// 覆盖成默认值。否则界面上写着 clawbench，挂载端却要填另一个。
func TestApplyWebDAV_ForcesFixedUsername(t *testing.T) {
	cfg := model.Config{WebDAV: model.WebDAVConfig{Username: "legacy-user"}}
	applyWebDAV(&cfg, map[string]any{
		"webdav": map[string]any{"username": "someone-else"},
	})
	assert.Equal(t, model.DefaultWebDAVUsername, cfg.WebDAV.Username)
}

// 相对路径必须被拒：它的落点取决于进程 CWD，换个启动方式就换了个目录。
func TestValidateWebDAV_RejectsRelativeRoot(t *testing.T) {
	err := validateWebDAV(map[string]any{
		"webdav": map[string]any{"root": "relative/dir"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absolute")
}

// 空 root 是合法的：它表示"没配"，由 handler 拒绝服务，而不是配置错误。
func TestValidateWebDAV_AllowsEmptyRoot(t *testing.T) {
	assert.NoError(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"root": ""},
	}))
}

// 用户名不可 PATCH：它不在 Fields 里，写进来会被 400 拒掉，而不是"保存成功
// 但没生效"。
func TestValidateWebDAV_UsernameIsNotPatchable(t *testing.T) {
	assert.False(t, WebDAV.Fields["webdav.username"], "the username must not be a patchable field")
	assert.False(t, Owns("webdav.username"), "nothing may claim ownership of webdav.username")
}

// 密码可以单独给（用户名固定，不需要配对）；空密码也合法——它表示"下次开启
// 共享时生成一个"。
func TestValidateWebDAV_PasswordOnly(t *testing.T) {
	assert.NoError(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"password": "pw"},
	}))
	assert.NoError(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"password": ""},
	}))
}

// 密码进 Basic 认证头，冒号和换行会破坏凭据解析。
func TestValidateWebDAV_RejectsColonInPassword(t *testing.T) {
	assert.Error(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"username": "dav", "password": "a:b"},
	}))
	assert.Error(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"username": "dav", "password": "a\nb"},
	}))
}

// 隐藏项按路径分量匹配，带分隔符的条目永远匹配不上——那是"以为写了路径，
// 实际什么都没隐藏"。
func TestValidateWebDAV_RejectsHidePaths(t *testing.T) {
	assert.Error(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"hide": []any{"sub/.env"}},
	}))
	assert.Error(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"hide": []any{""}},
	}))
	assert.NoError(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"hide": []any{".env", ".git"}},
	}))
}

// 字段必须真的挂在 WebDAV 声明上，否则 PATCH 会被 400 拒掉。
func TestWebDAVFeature_DeclaresEveryField(t *testing.T) {
	for _, path := range []string{
		"webdav.enabled",
		"webdav.root",
		"webdav.password",
		"webdav.read_only",
		"webdav.hide",
	} {
		assert.True(t, WebDAV.Fields[path], "%s must be patchable", path)
		assert.True(t, Owns(path), "%s must be owned", path)
	}
}

// 设置页只有一个文本框，提交的是逗号分隔字符串；手写 config.yaml 用的是真
// 列表。两种都必须生效——只认一种，另一种就会静默不隐藏任何东西。
func TestApplyWebDAV_HideAcceptsBothShapes(t *testing.T) {
	var listCfg model.Config
	applyWebDAV(&listCfg, map[string]any{
		"webdav": map[string]any{"hide": []any{".git", ".env"}},
	})
	assert.Equal(t, []string{".git", ".env"}, listCfg.WebDAV.Hide)

	var textCfg model.Config
	applyWebDAV(&textCfg, map[string]any{
		"webdav": map[string]any{"hide": " .git , node_modules ,.env "},
	})
	assert.Equal(t, []string{".git", "node_modules", ".env"}, textCfg.WebDAV.Hide,
		"a comma-separated string must be split and trimmed")
}

// 空字符串等于"不隐藏任何东西"，是合法输入，不是错误。
func TestApplyWebDAV_EmptyHideText(t *testing.T) {
	var cfg model.Config
	cfg.WebDAV.Hide = []string{".git"}
	applyWebDAV(&cfg, map[string]any{"webdav": map[string]any{"hide": ""}})
	assert.Empty(t, cfg.WebDAV.Hide)
}

func TestValidateWebDAV_HideShapes(t *testing.T) {
	assert.NoError(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"hide": ".git, node_modules"},
	}))
	assert.Error(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"hide": "sub/.git"},
	}), "a separator inside an entry can never match, so it must be rejected")
	assert.Error(t, validateWebDAV(map[string]any{
		"webdav": map[string]any{"hide": 42},
	}))
}

// ---------- 自动生成密码 ----------

// 开启共享而密码为空时必须补一个能用的密码。留空的后果不是"不安全"，而是
// "已启用却谁也连不上"——认证对空密码一律拒绝，界面上却显示已开启。
func TestApplyWebDAV_GeneratesPasswordWhenEnabledWithoutOne(t *testing.T) {
	cfg := &model.Config{}
	applyWebDAV(cfg, map[string]any{"webdav": map[string]any{"enabled": true}})

	require.NotEmpty(t, cfg.WebDAV.Password, "enabling without a password must generate one")
	assert.True(t, cfg.WebDAV.PasswordAuto, "the settings page shows it only when it is server-generated")
	assert.Len(t, cfg.WebDAV.Password, webdavAutoPasswordLen)
	// 生成的密码要能直接进 Basic 认证头：冒号和换行都会把凭据解析弄坏。
	assert.NotContains(t, cfg.WebDAV.Password, ":")
	assert.NotContains(t, cfg.WebDAV.Password, "\n")
	// 用户名为空时同样补默认值：只有密码没有用户名还是连不上。
	assert.Equal(t, model.DefaultWebDAVUsername, cfg.WebDAV.Username)
}

// 关着的时候不生成：那等于凭空往 config.yaml 里写一个此刻毫无用处的秘密。
func TestApplyWebDAV_DoesNotGenerateWhileDisabled(t *testing.T) {
	cfg := &model.Config{}
	applyWebDAV(cfg, map[string]any{"webdav": map[string]any{"enabled": false}})

	assert.Empty(t, cfg.WebDAV.Password)
	assert.False(t, cfg.WebDAV.PasswordAuto)
}

// 用户自己填的密码绝不能被覆盖，自动标记也必须清掉——否则设置页会把他自己
// 的密码当成"服务器生成的"摊在屏幕上。
func TestApplyWebDAV_KeepsUserPasswordAndClearsAutoFlag(t *testing.T) {
	cfg := &model.Config{WebDAV: model.WebDAVConfig{PasswordAuto: true, Password: "old-generated"}}
	applyWebDAV(cfg, map[string]any{"webdav": map[string]any{
		"enabled":  true,
		"password": "my-own-secret",
	}})

	assert.Equal(t, "my-own-secret", cfg.WebDAV.Password)
	assert.False(t, cfg.WebDAV.PasswordAuto)
}

// 已经生成过的密码不该在每次保存时重新生成：用户可能已经把它填进了访达。
func TestApplyWebDAV_DoesNotRegenerateExistingPassword(t *testing.T) {
	cfg := &model.Config{WebDAV: model.WebDAVConfig{Password: "already-there", PasswordAuto: true}}
	applyWebDAV(cfg, map[string]any{"webdav": map[string]any{"enabled": true}})

	assert.Equal(t, "already-there", cfg.WebDAV.Password)
	assert.True(t, cfg.WebDAV.PasswordAuto)
}

// 两次生成必须给出不同的值。用 math/rand 或固定种子会让这条立刻红。
func TestGenerateWebDAVPassword_IsRandomAndUsesSafeAlphabet(t *testing.T) {
	seen := make(map[string]bool, 64)
	for range 64 {
		pass, err := generateWebDAVPassword()
		require.NoError(t, err)
		assert.Len(t, pass, webdavAutoPasswordLen)
		assert.False(t, seen[pass], "generated password repeated within 64 draws")
		seen[pass] = true
		for _, c := range pass {
			assert.Contains(t, webdavPasswordAlphabet, string(c))
		}
	}
}

// 形近字符必须不在字符集里：这个密码要被人从屏幕上抄进挂载对话框。
func TestWebDAVPasswordAlphabet_OmitsLookalikes(t *testing.T) {
	for _, c := range "0O1lI" {
		assert.NotContains(t, webdavPasswordAlphabet, string(c),
			"%q reads as another character when copied by hand", c)
	}
}

// 默认用户名。
func TestDefaultWebDAV_SeedsUsername(t *testing.T) {
	cfg := &model.Config{}
	defaultWebDAV(cfg, func(string) bool { return false })
	assert.Equal(t, model.DefaultWebDAVUsername, cfg.WebDAV.Username)
}
