// Package plugins 是"功能"（feature）的服务端注册表。
//
// 它回答一个问题：这个服务器上有哪些功能、它们现在开没开、哪些 HTTP 路由属于
// 它们、以及它们各自的后台资源怎么起停。
//
// # 为什么只有声明
//
// 这个包**只依赖 internal/model**，与 internal/ai/backends 的位置和约束一致。
// Plugin 里刻意只放"声明"：Start / Stop / Reconfigure / OnDisable 是函数值，
// 由 cmd/server/main.go 在注册时注入。这样本包不需要 import service / handler /
// kb / mail，也就不会与它们成环（service 与 handler 都可能在别的方向上需要
// 读到功能状态）。
//
// # 唯一注册点
//
// 注册只发生在 cmd/server/main.go（registerPlugins），和
// `_ "clawbench/internal/ai/backends/claude"` 那批空白 import 同一个思路：
// main 是唯一知道所有实现的地方，注册表本身不认识任何实现。
//
// # 三种"关闭"不要合并
//
// 这里管的是**功能**（服务端开关）这一轴。能力（capability：环境/宿主本来
// 就没有）与偏好（preference：这台设备只是不显示入口）各有各的位置，不能
// 因为"统一"而并成一个布尔。Available 描述的是能力轴，它与 Enabled 是两件事：
// 终端可以 enabled=true 而 available=false（Windows 没有 PTY）。
package plugins

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"clawbench/internal/model"
)

// Plugin 是一个功能的完整自描述单元。
type Plugin struct {
	// ID 是稳定标识，同时是前端页签 id、/api/features 的键、i18n 错误键
	// 的前缀。全小写，不允许改（改了等于换了一个功能）。
	ID string

	// Section 是 config.yaml 里的段名（"mail" / "forge" / "kb" / …）。
	// 空表示这个功能没有服务端总开关（纯偏好型，如"统计"）。
	//
	// 它派生两件事：PATCH 白名单的守卫范围（该段下每个 yaml 字段都必须在
	// PatchableConfigPaths 里）与文档里"这个功能由哪个配置段控制"。
	// 白名单本身仍手写——反射派生白名单等于把安全边界交给反射。
	Section string

	// Enabled 读取当前是否开启。nil 表示恒开。
	//
	// 必须读实时值（model.ConfigInstance / model.TasksEnabled 这类包级
	// 全局），不能读启动时的快照：热更新会在进程生命周期内改它。
	Enabled func() bool

	// DefaultOn 只用于文档与"缺键当开"的语义声明（/api/features 的
	// defaultOn 字段）；真正的缺省值由 internal/plugin/config/<id>.go 的
	// Defaults 实现，经 config.ApplyDefaults 调用——唯一调用点是
	// cmd/server/main.go 的 pluginconfig.ApplyDefaults。
	DefaultOn bool

	// APIPrefixes 声明"这些路由属于我"。注册路由时命中的前缀会被自动套上
	// 功能门控（见 gate.go），因此新增一个接口只要落在前缀下就自动被拦，
	// 不需要任何人记得写检查。
	//
	// 写法：精确路径（"/api/mail/send"）或子树前缀（"/api/mail/"）都行，
	// 匹配规则见 ForRoute。有 Section 的插件必须声明它（守卫测试会拒绝空值）。
	APIPrefixes []string

	// MountRoutes 挂载这个功能的 HTTP 接口。
	//
	// 生产环境由 handler.RegisterRoutes 构造好 Mount 之后遍历注册表调用。
	// 注册表为空时（handler 自己的单测）一条插件路由都不会挂——那是既定语义，
	// 不是降级：插件接口的测试在各自的包内，需要完整路由表的 handler 用例
	// 显式注册全部插件。
	//
	// 挂载函数住在插件包自己里（internal/plugin/<id>/routes.go），所以删掉那个
	// 目录就等于删掉这个功能的接口。它引用 httpx / filex 这些公共层，不引用
	// handler。
	//
	// 声明了 APIPrefixes 的插件必须有 MountRoutes（cmd/server 的守卫会拒绝
	// 空值），否则接口一条都不会挂上，功能"开着但全是 404"。
	MountRoutes func(Mount)

	// Start / Stop / Reconfigure 是后台资源的生命周期。
	//
	// Start 必须幂等（重复调用不叠加 goroutine），Stop 必须幂等。
	// Reconfigure 在热更新后调用，用于"改了间隔 / 改了批次大小"这类不需要
	// 重启的调整。三者都可为 nil。
	Start       func(cfg model.Config)
	Stop        func()
	Reconfigure func(cfg model.Config)

	// OnDisable 在开关从 true 变 false **且配置已成功落盘之后**调用，
	// 用于"关闭即撤销"这类不可逆动作（清空仓库绑定、撤销分享链接、
	// 取消运行中的任务）。返回 warnings（部分失败时报告给客户端，但不回滚
	// 配置）。
	//
	// 时机不能改：先撤销再写盘失败会毁掉用户的数据，而开关其实还开着。
	OnDisable func() []string

	// SwitchEffect 是**双向**的开关效果，用于 OnDisable 表达不了的功能。
	//
	// OnDisable 只有一个方向（从开到关），而有些开关两个方向都有不可逆动作：
	// 任务总开关关掉要取消运行中的执行并丢弃排队事件，打开要重排 cron。
	// 用 OnDisable 表达不了"打开时也要做事"，于是这个功能以前被留在
	// handler 里（applyFeatureDisableEffects），成了"插件化没做完"的那一块。
	//
	// 与 OnDisable 的分工：OnDisable 表示"关闭即撤销"（分享链接、仓库绑定），
	// 语义明确所以保留；SwitchEffect 表示"开关两个方向都要动状态"。
	// 两者互斥——同一个插件只声明其中一个，否则关闭时会被调用两次。
	//
	// 时机与 OnDisable 完全一致：配置写盘**成功之后**。返回值是 warnings。
	SwitchEffect func(enabled bool) []string

	// DisabledMsgKey 是接口被拒时的 i18n 键（如 "ForgeDisabled"）。
	// 空则按 DisabledKey 的约定从 ID 推导。
	DisabledMsgKey string

	// KeepVisibleWhenDisabled 声明"关闭时不隐藏前端入口"。
	//
	// 这是"关闭即隐藏"规则的唯一例外，只给这样一种功能：它关着时自己的面板
	// 就是唯一解释该怎么办的地方（自我提升：关着时面板显示「未开启 + 去设置」
	// 并照常展示历史与记忆）。声明它的插件必须同样声明 GateExempt，让那个
	// 面板要读的接口在关闭时仍然可用——否则入口留着却一片 409。
	KeepVisibleWhenDisabled bool

	// DisabledStatus 是拒绝时的 HTTP 状态码。0 表示 409 Conflict
	// （"你有权限，功能关着"，客户端统一处理）。终端用它报 503，
	// 因为那是"运行时没起来"而不是"被关掉了"。
	DisabledStatus int

	// Available 是**运行时**可用性（不是配置）：宿主跑不跑得起来。
	// nil 表示恒可用。目前只有终端会 false（平台没有 PTY）。注意只看能力，
	// 不看功能开关：开关关着是 Enabled 那一轴的事。
	//
	// 与 Enabled 是两条轴：enabled=true + available=false 表示"功能开着，
	// 但这台服务器跑不了"，前端要灰显并给出原因，而不是隐藏。
	Available func() bool

	// GateExempt 列出"功能关着也必须能访问"的路径（如 Forge 的
	// GET /api/forge/binding：前端靠它判断"未绑定"，关闭时它要返回空而
	// 不是 409）。豁免必须显式声明，不能靠漏配前缀。
	//
	// 写法："路径" 表示所有方法豁免；"METHOD 路径" 只豁免该方法
	// （Forge 的 binding 就是这样：GET 放行、POST/DELETE 仍被拒）。
	GateExempt []string

	// ConfigFields 列出这个插件**允许被 PATCH /api/config 修改**的配置路径，
	// 以及它们与插件语义的关系。
	//
	// 它反转了原来的依赖方向：以前是"插件的段下每个字段都必须出现在
	// handler 的 PatchableConfigPaths 白名单里"（插件被迫去适配 handler 的
	// 一张大表）；现在插件自己交清单，handler 在启动时把全部插件的清单
	// 并进白名单。
	//
	// 白名单本身仍然手写（反射派生 = 把安全边界交给反射），只是它从
	// "一张 200 行的全局表"变成了"每个插件一张小表 + 无主的那些还在原处"。
	//
	// 键是完整路径（"mail.sync_interval_minutes"），值为 true。说明写在
	// 字面量上方的注释里——不放进 map 的值，因为那些文字是给维护者看的
	// 文档，不是会展示给用户的数据，放进字符串只会被 i18n 守卫拦下。
	//
	// 清单本身住在 internal/plugin/config/<id>.go，这里只是把它挂到插件上：
	// handler 的 PATCH 白名单读同一份，所以不存在"插件声明了但 PATCH 不认"。
	// 归属与注册表是否对得上由 TestPluginRegistry_ConfigOwnershipMatchesFeatures 钉住。
	ConfigFields map[string]bool
}

// Mount 是挂载一条路由的能力，由 handler.RegisterRoutes 构造后交给各功能的
// 挂载函数（internal/plugin/<id>/routes.go）。
//
// 三个方法分别对应三种路由：要登录的（Auth）、故意免登录的（Public）、
// 以及"套中间件链但不套鉴权"的（Raw，用于必须给重定向而不是 JSON 401 的
// 入口）。之所以是 struct 而不是几个函数参数，是为了以后加"挂静态资源"时
// 不用改所有功能的签名。
//
// 它住在 plugins 包而不是 handler 包，是为了让挂载函数的签名稳定：功能
// 文件只依赖这一个类型，不必认识 middleware、Gate、routeTable。
type Mount struct {
	// Auth 挂一条**需要登录**的路由。功能门控、鉴权中间件、路由表登记
	// 都由构造方负责，插件不需要（也不能）自己套。
	Auth func(pattern string, handler http.HandlerFunc)

	// Public 挂一条**故意不需要登录**的路由。每一条的免鉴权理由都必须写在
	// 调用处 —— OpenAPI 里对应的操作要有 `security: []`，否则守卫测试会红。
	Public func(pattern string, handler http.HandlerFunc)

	// Raw 挂一条"需要登录但不要鉴权中间件"的路由：中间件链照常套，鉴权由
	// handler 自己做。用于那些必须在未登录时给出**重定向**而不是 JSON 401
	// 的入口（/share-target：浏览器从系统分享面板跳过来，看到一坨 JSON 只会
	// 以为坏了）。登记为 authenticated=true，与 OpenAPI 的 security 一致。
	//
	// nil 时退化为 Auth：挂载方拿不到 Raw 只说明装配代码旧了，那条路由仍必须
	// 受保护。绝不能退化到 Public——那会把一个能写文件的入口变成免登录。
	Raw func(pattern string, handler http.HandlerFunc)
}

// DisabledKey 返回拒绝请求时使用的 i18n 键。
//
// 约定：<ID 首字母大写>Disabled，例如 "forge" → "ForgeDisabled"。
// 由两截词拼成的 ID 用连字符或下划线写（"self-improve" → "SelfImproveDisabled"），
// 否则用户看到的会是 "SelfimproveDisabled" 这种生造词。
func (p *Plugin) DisabledKey() string {
	if p.DisabledMsgKey != "" {
		return p.DisabledMsgKey
	}
	if p.ID == "" {
		return ""
	}
	parts := strings.FieldsFunc(p.ID, func(r rune) bool { return r == '-' || r == '_' })
	for i, part := range parts {
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, "") + "Disabled"
}

// DisabledHTTPStatus 返回拒绝请求时使用的状态码，0 归一为 409。
func (p *Plugin) DisabledHTTPStatus() int {
	if p.DisabledStatus == 0 {
		return 409
	}
	return p.DisabledStatus
}

// IsEnabled 报告功能是否开启（Enabled 为 nil 视为恒开）。
func (p *Plugin) IsEnabled() bool {
	return p.Enabled == nil || p.Enabled()
}

// IsAvailable 报告运行时是否可用（Available 为 nil 视为恒可用）。
func (p *Plugin) IsAvailable() bool {
	return p.Available == nil || p.Available()
}

// IsGateExempt 报告 method + path 是否落在豁免清单里。
//
// 这里比 ForRoute 严格，因为"豁免"是在开一个洞：
//   - 尾部带 "/" 的条目是子树，只豁免它**下面**的路径（"/api/tasks/" 不会
//     顺手放过 "/api/tasks" —— 那正是"新建任务"要拦的那条）；
//   - 不带 "/" 的条目是精确路径，不做前缀匹配（"/api/forge/binding" 不会
//     放过 "/api/forge/binding-extra"）。
//
// 带方法前缀的条目只豁免该方法。
func (p *Plugin) IsGateExempt(method, path string) bool {
	for _, entry := range p.GateExempt {
		exemptMethod, target := splitMethodSpec(entry)
		if exemptMethod != "" && !strings.EqualFold(exemptMethod, method) {
			continue
		}
		if exemptPathMatches(path, target) {
			return true
		}
	}
	return false
}

// exemptPathMatches 按 IsGateExempt 的严格语义匹配。
func exemptPathMatches(path, target string) bool {
	if strings.HasSuffix(target, "/") {
		// Subtree: strictly below the prefix.
		return strings.HasPrefix(path, target)
	}
	return trimPath(path) == target
}

// splitMethodSpec 拆开可选的 "METHOD 路径" 写法。
func splitMethodSpec(entry string) (method, path string) {
	if i := strings.IndexByte(entry, ' '); i > 0 {
		return entry[:i], strings.TrimSpace(entry[i+1:])
	}
	return "", strings.TrimSpace(entry)
}

var (
	mu      sync.RWMutex
	byID    = map[string]*Plugin{}
	ordered []*Plugin // 按 ID 升序，Register 时维护
	// configPathOwner 是 ConfigFields 的反向索引（path → 主张它的插件）。
	// Register 时建立，Register 时查重，因此不存在两份清单对不上的窗口。
	configPathOwner = map[string]*Plugin{}
)

// Register 把一个功能登记进注册表。
//
// 重复 ID、空 ID、非法前缀都是编程错误，直接 panic：静默覆盖会让两个功能
// 抢同一批路由，而那是排查起来最费劲的一类 bug。
func Register(p *Plugin) {
	if p == nil {
		panic("plugins: Register(nil)")
	}
	if p.ID == "" {
		panic("plugins: Register with empty ID")
	}
	for _, prefix := range p.APIPrefixes {
		if !strings.HasPrefix(prefix, "/") {
			panic(fmt.Sprintf("plugins: %s declares APIPrefix %q, which must start with /", p.ID, prefix))
		}
	}
	for _, exempt := range p.GateExempt {
		if _, target := splitMethodSpec(exempt); target == "" {
			panic(fmt.Sprintf("plugins: %s declares an empty GateExempt entry", p.ID))
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if _, dup := byID[p.ID]; dup {
		panic(fmt.Sprintf("plugins: duplicate plugin ID %q", p.ID))
	}
	// 两个插件声明同一个配置路径，说明这个字段被两个功能同时主张，谁也说不清
	// 关掉其中一个该不该拦住它。和重复 ID 一样是编程错误，启动即崩——放在
	// 每个请求都会走的 IsPatchablePath 里会让它变成"保存设置随机 500"。
	for path := range p.ConfigFields {
		if prev, dup := configPathOwner[path]; dup {
			panic(fmt.Sprintf(
				"plugins: config path %q is claimed by both %q and %q", path, prev.ID, p.ID))
		}
	}
	for path := range p.ConfigFields {
		configPathOwner[path] = p
	}
	byID[p.ID] = p
	// 保持 ordered 按 ID 升序：/api/features 与 worker 启停顺序都要稳定，
	// 不能依赖注册调用的先后。
	ordered = append(ordered, p)
	slices.SortFunc(ordered, func(a, b *Plugin) int { return strings.Compare(a.ID, b.ID) })
}

// Lookup 按 ID 查找插件，未注册返回 nil。
func Lookup(id string) *Plugin {
	mu.RLock()
	defer mu.RUnlock()
	return byID[id]
}

// All 返回全部插件（按 ID 升序的副本）。
func All() []*Plugin {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]*Plugin, len(ordered))
	copy(out, ordered)
	return out
}

// ForRoute 返回声明了 path 所属前缀的插件，没有则 nil。
//
// 规则（两条都要，缺一条就会出错）：
//
//   - **最长前缀优先**："/api/git/stats" 的声明要压过 "/api/git/"。
//   - **按路径段边界匹配**：前缀 "/api/mail" 不能匹配 "/api/mailbox"。
//     实现上就是"路径相等，或路径以 前缀+"/" 开头"，因此两端尾部的 "/"
//     先被抹平——路由表里 "/api/tasks" 与 "/api/tasks/" 是两个 pattern，
//     而插件只声明一次，两种写法都必须命中。
func ForRoute(path string) *Plugin {
	mu.RLock()
	defer mu.RUnlock()
	var best *Plugin
	bestLen := -1
	for _, p := range ordered {
		for _, prefix := range p.APIPrefixes {
			if !PrefixMatchesPath(prefix, path) {
				continue
			}
			// 用规范化后的长度比较，避免 "/api/x/" 与 "/api/x" 互相打架。
			if n := len(trimPath(prefix)); n > bestLen {
				best, bestLen = p, n
			}
		}
	}
	return best
}

// IsFeatureSwitchPath 报告 path 是否正好是某个已注册插件 config 段的总开关
// （"<section>.enabled"）。
//
// 它让"新增一个功能开关"不必再往 handler 的 hotReloadFields 里补一行。那个
// 白名单决定 PATCH 的响应是即时生效还是 needs_restart；而功能开关在 PATCH
// 时已经由插件生命周期起停过了（syncPluginLifecycle），报"需要重启"是错的。
// 白名单本身保持手写（它是"哪些字段热更新"的文档），这里只是让功能开关这
// 一类不再需要重复登记。
//
// 只认已注册插件声明的 Section：一个不存在的段（或子配置项，如
// "mail.sync_interval_minutes"）返回 false，交给白名单判断。
func IsFeatureSwitchPath(path string) bool {
	section, ok := strings.CutSuffix(path, ".enabled")
	if !ok || section == "" {
		return false
	}
	mu.RLock()
	defer mu.RUnlock()
	for _, p := range ordered {
		if p.Section == section {
			return true
		}
	}
	return false
}

// Reset 清空注册表。**仅供测试**：生产代码里注册表一旦建立就不该再变，
// 否则已经套上 Gate 的路由与 /api/features 会互相矛盾。
func Reset() {
	mu.Lock()
	defer mu.Unlock()
	byID = map[string]*Plugin{}
	ordered = nil
	configPathOwner = map[string]*Plugin{}
}

// ConfigPaths 汇总全部插件声明的可修改配置路径（path → 主张它的插件）。
//
// handler 用它把白名单里"属于某个功能"的那一部分交给插件自己维护，剩下的
// 无主字段（user.nickname、upload.max_size_mb、chat.* 这类不属于任何功能的）
// 仍然留在 handler 的手写白名单里。
//
// 冲突检测在 Register 里做，不在这里：这里是每个 PATCH 请求都会走的热路径
// （见 handler.IsPatchablePath），把 panic 放在这儿会让一个编程错误变成
// "每次保存设置都 500"，而不是"启动即崩、一眼看出是谁重复声明了"。
// 与 Register 对重复 ID 直接 panic 同一个口径。
func ConfigPaths() map[string]*Plugin {
	mu.RLock()
	defer mu.RUnlock()
	out := make(map[string]*Plugin, len(configPathOwner))
	for path, p := range configPathOwner {
		out[path] = p
	}
	return out
}

// trimPath 抹平尾部斜杠，让精确路径与子树前缀共用一套比较。
func trimPath(path string) string {
	if path == "/" {
		return path
	}
	return strings.TrimSuffix(path, "/")
}

// PrefixMatchesPath 报告 path 是否落在 prefix 上（精确或按路径段边界），
// 两侧尾部斜杠都会被抹平。
//
// 它是"这个前缀是否覆盖这条路由"的唯一实现：ForRoute 用它做归属判断，
// 守卫测试用它逐个前缀核对"每个声明都真的命中路由"。测试里必须按**前缀**
// 计数——只判断 ForRoute(pattern)==插件 会让一个写错的前缀（/api/git/clocx）
// 被同插件的另一个前缀掩盖，那条路由就静默脱管了。
//
// 例："/api/mail" 命中 "/api/mail" 与 "/api/mail/send"，不命中 "/api/mailbox"。
func PrefixMatchesPath(prefix, path string) bool {
	return pathMatches(trimPath(path), prefix)
}

// pathMatches 报告已规范化的路径是否落在 prefix 上（精确或按段边界）。
func pathMatches(cleanPath, prefix string) bool {
	norm := trimPath(prefix)
	if norm == "" || norm == "/" {
		return false
	}
	return cleanPath == norm || strings.HasPrefix(cleanPath, norm+"/")
}
