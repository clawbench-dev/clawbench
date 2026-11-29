// Package apphost 托管"用户自己写的应用"：读清单、起停进程、分端口、发令牌、
// 管私有目录。
//
// # 它不是什么
//
// 它不是 internal/plugin 那种编译期插件。插件是随主程序一起发布、和主程序同生
// 共死的内部模块；应用是**用户放进去的数据**，有自己的进程（或干脆没有进程），
// 能装能删。两者唯一相像的地方是"都挂在左侧面板上"。
//
// # 两种形态
//
//   - KindHosted：应用自带一个进程。平台负责起停、分配端口、反向代理，应用后端
//     拿作用域令牌回调平台接口。
//   - KindFrontend：只有页面，没有进程也没有端口。请求由平台以**真实用户身份**
//     代发，页面拿不到任何长期凭证。
//
// 两种形态的身份、启动、安全三处走法完全不同，所以不合并成"带后台但后台为空"。
// 合并的代价是接第二种形态时第一种要返工。
//
// # 为什么清单是文件而不是数据库
//
// 第一版只需要"能被读到"。清单的字段还在长（能力声明、版本、分享归属……），
// 这个阶段每加一个字段都改表结构是纯粹的浪费。等字段稳定了再谈落库。
package apphost

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Kind 是应用的形态。零值不是任何一种合法形态，故意如此：
// 漏配必须被拒绝，而不是悄悄当成某个默认值跑起来。
type Kind string

const (
	// KindHosted 表示应用自带一个进程，由平台托管起停。
	KindHosted Kind = "hosted"
	// KindFrontend 表示只有页面，没有进程、没有端口、没有自己的目录。
	KindFrontend Kind = "frontend"
)

// Valid 报告 k 是不是一个认识的形态。
func (k Kind) Valid() bool {
	return k == KindHosted || k == KindFrontend
}

// Manifest 是一个应用的清单。它对应 {data-dir}/apps/<id>/manifest.json。
//
// 字段名与 JSON 一致，因为这份文件是给用户手写/改的（样例应用就是这么教人的）。
type Manifest struct {
	// ID 是应用的唯一标识，同时是目录名。只能是小写字母、数字、连字符。
	ID string `json:"id"`

	// Name 是显示名，可以随便写。
	Name string `json:"name"`

	// Kind 决定这个应用走哪条路。必填。
	Kind Kind `json:"kind"`

	// Description 一句话说明，显示在应用列表里。
	Description string `json:"description,omitempty"`

	// Icon 是应用自己的图标，相对应用目录的路径（如 "icon.svg"）。
	//
	// 读不起来或格式不认时**不影响应用可用**，只是退回默认图标：图标是装饰，
	// 不该因为它写错就整条应用被判坏。
	Icon string `json:"icon,omitempty"`

	// —— 以下字段只有 KindHosted 有意义 ——

	// Command 是启动命令，第一个元素是可执行文件，其余是参数。
	// 平台按 WorkingDir 解析相对路径。
	Command []string `json:"command,omitempty"`

	// WorkingDir 是启动时的工作目录，相对应用目录解析。
	// 留空表示应用目录本身。
	WorkingDir string `json:"workingDir,omitempty"`

	// Env 是启动时额外注入的环境变量。
	// APP_PORT 由平台分配后注入，不能在这里写（写了会被覆盖）。
	Env map[string]string `json:"env,omitempty"`

	// HealthPath 是健康检查路径，如 "/healthz"。平台在分配端口后轮询它，
	// 返回 2xx 才算启动成功。留空表示只看进程是否活着。
	HealthPath string `json:"healthPath,omitempty"`

	// RestartOnFailure 表示进程异常退出时是否自动重启一次。
	RestartOnFailure bool `json:"restartOnFailure,omitempty"`

	// —— 以下字段两种形态都有意义 ——

	// Capabilities 声明这个应用要用平台哪些能力。没写的一律按"不许"处理。
	// 这是白名单，不是黑名单：新的能力加进来时，老应用自动拿不到。
	Capabilities []string `json:"capabilities,omitempty"`

	// Entry 是 KindFrontend 的入口页面，相对应用目录解析，默认 "index.html"。
	Entry string `json:"entry,omitempty"`
}

// 应用 id 允许的字符。刻意收窄到小写+数字+连字符：id 同时是目录名、
// 路由片段和令牌里的一个字段，放宽任何一个字符都要在三个地方同时防注入。
var idPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// Validate 校验清单是否可用。返回的错误是给用户看的，要说清哪个字段不对。
func (m *Manifest) Validate() error {
	if m.ID == "" {
		return fmt.Errorf("id is required")
	}
	if !idPattern.MatchString(m.ID) {
		return fmt.Errorf("id %q is invalid: use lowercase letters, digits and hyphens, 1-64 chars, not starting or ending with a hyphen", m.ID)
	}
	if !m.Kind.Valid() {
		// 零值（漏写 kind）落在这一支，报错信息要直接点出"你没写"。
		return fmt.Errorf("kind %q is invalid: must be %q or %q", m.Kind, KindHosted, KindFrontend)
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("name is required")
	}

	switch m.Kind {
	case KindHosted:
		if len(m.Command) == 0 {
			return fmt.Errorf("kind %q requires command", KindHosted)
		}
		if strings.TrimSpace(m.Command[0]) == "" {
			return fmt.Errorf("command[0] is required")
		}
		for i, k := range m.Command {
			if strings.ContainsRune(k, 0) {
				return fmt.Errorf("command[%d] contains a NUL byte", i)
			}
		}
		// 这两个变量都是平台注进去的事实，写进清单只会与平台打架：应用
		// 照着一个假端口起服务，症状是"起来了但打不通"。
		for _, reserved := range []string{envAppPort, envAppWorkspace} {
			if _, ok := m.Env[reserved]; ok {
				return fmt.Errorf("env must not set %s: the platform provides it", reserved)
			}
		}
	case KindFrontend:
		// 纯前端没有进程，写了启动配置说明这个人误会了形态，直接报错比默默忽略好。
		if len(m.Command) > 0 {
			return fmt.Errorf("kind %q must not set command (it has no process)", KindFrontend)
		}
		if m.HealthPath != "" {
			return fmt.Errorf("kind %q must not set healthPath (it has no process to check)", KindFrontend)
		}
	}

	return nil
}

// envAppPort 是平台分配给应用进程的端口变量名。
const envAppPort = "APP_PORT"

// envAppWorkspace 是平台告诉应用"你的私有目录在哪"的变量名。
const envAppWorkspace = "APP_WORKSPACE" //nolint:gosec // 环境变量名，不是凭据

// EntryFile 返回纯前端形态的入口文件名。
func (m *Manifest) EntryFile() string {
	if m.Entry == "" {
		return "index.html"
	}
	return m.Entry
}

// HasCapability 报告清单里有没有声明某项能力。
//
// 大小写不敏感：清单是人手写的，"File.Read" 和 "file.read" 应当等价。
func (m *Manifest) HasCapability(name string) bool {
	for _, c := range m.Capabilities {
		if strings.EqualFold(c, name) {
			return true
		}
	}
	return false
}

// LoadManifest 读一个应用的清单文件。
func LoadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	// 未知字段按错处理：手写清单里拼错一个字段名，静默忽略会让人以为生效了。
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return &m, nil
}
