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
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"clawbench/internal/cardkit"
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

	// MCP 是这个应用对外提供的 MCP 服务。装上应用，这些服务就加进平台的服务
	// 列表；卸载时随应用一起消失。它们不写进用户的配置文件，应用目录是唯一来源。
	MCP []AppMCP `json:"mcp,omitempty"`

	// Entry 是 KindFrontend 的入口页面，相对应用目录解析，默认 "index.html"。
	Entry string `json:"entry,omitempty"`

	// Hidden 表示这个应用不出现在左栏的应用列表里。卡片专用应用用它：
	// 它只负责在聊天里渲染卡片，作为一个可打开的页签没有意义。
	Hidden bool `json:"hidden,omitempty"`

	// Card 把这个应用声明成一种聊天卡片。两种形态都可以声明：卡片是一个同页
	// 模块，不需要进程；带后台的应用可以让模块通过 request 读自己的后端。
	//
	// 声明之后，模型按 Prompt 的格式输出标签，平台在回合结束时把标签换成卡片块，
	// 聊天里再加载这个应用的模块来渲染。卡片长什么样、点了做什么都在应用里，
	// 平台只负责"哪张卡、什么数据、能做什么"。
	Card *Card `json:"card,omitempty"`

	// Outbound 声明这个应用能访问的外部服务，键是服务名。
	//
	// 应用运行时只能报名字，报不出新地址——这是 net.fetch 能力的全部边界。
	// 可以声明任意多条，但目标地址不能重复。
	Outbound map[string]OutboundService `json:"outbound,omitempty"`
}

// OutboundService 是一条出站服务声明。
type OutboundService struct {
	// URL 是地址**前缀**，必须以 / 结尾。应用只能在它后面追加片段。
	URL string `json:"url"`
	// Methods 是允许的 HTTP 方法。留空默认只有 GET。
	Methods []string `json:"methods,omitempty"`
	// Headers 是允许调用方自带的请求头名（白名单）。留空表示一个都不给。
	//
	// 平台无关地带什么鉴权头由应用自己决定（见设计文档第五节：平台不托管
	// 凭证），但只有这里列出的头才能出现在请求里。
	Headers []string `json:"headers,omitempty"`
}

// AppMCP 是应用清单里声明的一条 MCP 服务。
//
// 形状和平台的全局服务表一致，但只收两种传输：stdio 和 http。sse 明确不收——
// 它是被 streamable HTTP 取代的旧传输，应用没必要从这条旧路开始。
type AppMCP struct {
	// Name 是服务名。会作为 ACP 的 server name 发给智能体，必须稳定且唯一。
	Name string `json:"name"`
	// Transport 是 "stdio" 或 "http"。
	Transport string `json:"transport"`
	// Command / Args / Env 只对 stdio 有意义。
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// URL / Headers 只对 http 有意义。
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Card 是应用清单里的卡片声明。
type Card struct {
	// Tag 是模型要输出的标签名，如 "scheduled-task"。
	Tag string `json:"tag"`
	// Title 是卡片没有数据时的显示名。
	Title string `json:"title,omitempty"`
	// Fallback 是应用加载失败时显示的纯文本模板，属性用 {{name}} 占位。
	Fallback string `json:"fallback,omitempty"`
	// Attributes 声明标签允许携带的属性。
	Attributes []CardAttribute `json:"attributes,omitempty"`
	// Prompt 是注入给模型的格式说明。
	Prompt string `json:"prompt"`
	// PromptScope 决定注入位置："always" 或 "command:<name>"。
	PromptScope string `json:"promptScope"`
	// DataSource 非空表示卡片只带 id，数据由平台按这个来源读取。
	DataSource string `json:"dataSource,omitempty"`
	// Icon 是卡片头部的小图标，目前支持 "clock"（定时任务）；未知值退回
	// 通用卡片图标，不影响可用性。
	Icon string `json:"icon,omitempty"`
	// Entry 是卡片模块，相对应用目录，默认 "card.js"。
	Entry string `json:"entry,omitempty"`
	// IDField 是 details 里表示记录 id 的字段，默认 "id"。
	IDField string `json:"idField,omitempty"`
	// ReadPath 是带后台应用按 id 取卡片数据的相对路径模板，如
	// "/api/todos/{{id}}"。设置后卡片模块的 readCard() 会通过平台代理请求
	// 应用自己的后端；纯前端应用没有后端，改用 DataSource。
	ReadPath string `json:"readPath,omitempty"`
}

// CardAttribute 声明一个标签属性。
type CardAttribute struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
	Type     string `json:"type,omitempty"`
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
	// Kind 可以从 command 推导，所以它不再是作者必须回答的问题：
	// 写了 command 就是带后台，没写就是纯前端。显式写 kind 也接受，但必须
	// 与 command 自洽——不一致时按错处理，而不是静默选其中一个。
	if err := m.deriveKind(); err != nil {
		return err
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("name is required")
	}

	if err := m.validateKindFields(); err != nil {
		return err
	}

	if m.Hidden && m.Card == nil {
		return fmt.Errorf("hidden requires a card declaration: a hidden app with no card is unreachable")
	}

	// 能力名必须出现在能力表里。写错一个字母时，应用会在第一次调用才 403；
	// 这里在装的时候就报出来，并告诉它有哪些可选。
	for _, name := range m.Capabilities {
		if !IsKnownCapability(name) {
			return fmt.Errorf("capabilities: %q is unknown (known: %s)", name, strings.Join(KnownCapabilities(), ", "))
		}
	}

	if m.Card != nil {
		if err := m.validateCard(); err != nil {
			return err
		}
	}

	if err := m.validateOutbound(); err != nil {
		return err
	}

	return m.validateMCP()
}

// outboundMethodsAccepted 是允许声明的 HTTP 方法。
//
// CONNECT 与 TRACE 刻意不在其中：前者是建隧道（等于放开任意目标），后者是
// 回显请求（没有任何"调服务"的用途）。
var outboundMethodsAccepted = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true,
}

// outboundNamePattern 是服务名允许的字符，与能力名同一套规则。
var outboundNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,62}[a-z0-9])?$`)

// validateOutbound 校验出站声明。
//
// 这里的每一条都是"装的时候报错比跑起来才 403 好"：清单是人手写的，写错了
// 却静默忽略，人会在应用跑起来之后才发现某个接口永远调不通。
func (m *Manifest) validateOutbound() error {
	if len(m.Outbound) == 0 {
		return nil
	}
	// 声明了出站却没有能力位：两边必须一致，否则"清单写了却没权限"会让人
	// 以为清单没生效。
	if !m.HasCapability(CapabilityNetFetch) {
		return fmt.Errorf("outbound is declared but capability %q is missing", CapabilityNetFetch)
	}

	seenURL := make(map[string]string, len(m.Outbound))
	for name, svc := range m.Outbound {
		if !outboundNamePattern.MatchString(name) {
			return fmt.Errorf("outbound: %q is not a valid service name (lowercase letters, digits, dots and hyphens, 1-64 chars)", name)
		}
		field := fmt.Sprintf("outbound[%q].url", name)
		if err := ValidateOutboundURL(field, svc.URL); err != nil {
			return err
		}
		// 同一个地址挂两个名字：改一处漏一处，出问题时对不上是谁在调。
		normalized := strings.ToLower(strings.TrimSpace(svc.URL))
		if prev, ok := seenURL[normalized]; ok {
			return fmt.Errorf("outbound: %q and %q point at the same url", prev, name)
		}
		seenURL[normalized] = name

		for _, method := range svc.Methods {
			up := strings.ToUpper(strings.TrimSpace(method))
			if !outboundMethodsAccepted[up] {
				return fmt.Errorf("outbound[%q].methods: %q is not allowed (allowed: GET, POST, PUT, PATCH, DELETE, HEAD)", name, method)
			}
		}
		for _, h := range svc.Headers {
			if err := validateOutboundHeader(h); err != nil {
				return fmt.Errorf("outbound[%q].headers: %w", name, err)
			}
		}
	}
	return nil
}

// outboundHeadersDenied 是无论清单怎么写都会被剥掉的请求头。
//
// 它们改的是"这个请求算谁的、发到哪"：Cookie 会带上平台的登录态，Host 会换掉
// 目标，其余几个是逐跳控制头。
var outboundHeadersDenied = map[string]bool{
	"host":                true,
	"cookie":              true,
	"origin":              true,
	"referer":             true,
	"connection":          true,
	"content-length":      true,
	"transfer-encoding":   true,
	"keep-alive":          true,
	"te":                  true,
	"trailer":             true,
	"upgrade":             true,
	"proxy-authorization": true,
}

// headerNamePattern 是 RFC 7230 的 token 规则，收窄到常见字符。
var headerNamePattern = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+\-.^_` + "`" + `|~]+$`)

func validateOutboundHeader(h string) error {
	name := strings.TrimSpace(h)
	if name == "" {
		return fmt.Errorf("empty header name")
	}
	if !headerNamePattern.MatchString(name) {
		return fmt.Errorf("%q is not a valid header name", h)
	}
	lower := strings.ToLower(name)
	if outboundHeadersDenied[lower] {
		return fmt.Errorf("%q can never be forwarded", h)
	}
	if strings.HasPrefix(lower, "x-clawbench-") {
		return fmt.Errorf("%q is a platform header", h)
	}
	return nil
}

// deriveKind 从 command 推导形态，并校验显式写下的 kind 与之自洽。
//
// 为什么把 kind 变成推导而不是继续必填：写应用的人要回答的第一个问题是
// "我这个应用算哪种"，而这个问题的答案其实只有一个事实来源——有没有要启动的
// 进程。两个来源（kind 与 command）能表达同一件事，就必然会有人写得不一致，
// 而无论平台选哪一个，另一个人都会觉得"我明明写了"。
func (m *Manifest) deriveKind() error {
	hasCommand := len(m.Command) > 0
	switch m.Kind {
	case "":
		// 没写：按事实推断。
		if hasCommand {
			m.Kind = KindHosted
		} else {
			m.Kind = KindFrontend
		}
		return nil
	case KindHosted:
		if !hasCommand {
			return fmt.Errorf("kind %q requires command: a hosted app is one that runs a process", KindHosted)
		}
	case KindFrontend:
		if hasCommand {
			return fmt.Errorf("kind %q must not set command (it has no process); drop kind or drop command", KindFrontend)
		}
	default:
		return fmt.Errorf("kind %q is invalid: must be %q or %q", m.Kind, KindHosted, KindFrontend)
	}
	return nil
}

// validateKindFields checks the fields that only make sense for one kind.
// Split out of Validate to keep that function's branching readable.
func (m *Manifest) validateKindFields() error {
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

// MCP transports an app may declare. sse is deliberately absent from the
// accepted set: it is the transport streamable HTTP replaced.
const (
	mcpTransportStdio = "stdio"
	mcpTransportHTTP  = "http"
	mcpTransportSSE   = "sse"
)

// URL schemes accepted for MCP endpoints.
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// validateMCP checks the servers an app brings with it.
//
// 名字必须唯一：它同时是发给智能体的 server name 和去重键，两条同名服务会让
// 其中一条静默消失。传输只收 stdio / http；sse 是被取代的旧传输，不收。
func (m *Manifest) validateMCP() error {
	seen := make(map[string]bool, len(m.MCP))
	for i, s := range m.MCP {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			return fmt.Errorf("mcp[%d].name is required", i)
		}
		if seen[name] {
			return fmt.Errorf("mcp[%d].name %q is duplicated", i, name)
		}
		seen[name] = true

		switch s.Transport {
		case mcpTransportStdio:
			if strings.TrimSpace(s.Command) == "" {
				return fmt.Errorf("mcp[%d] (%s): stdio requires command", i, name)
			}
			if s.URL != "" {
				return fmt.Errorf("mcp[%d] (%s): stdio must not set url", i, name)
			}
		case mcpTransportHTTP:
			if err := validateHTTPURL(fmt.Sprintf("mcp[%d].url", i), s.URL); err != nil {
				return err
			}
			if s.Command != "" || len(s.Args) > 0 || len(s.Env) > 0 {
				return fmt.Errorf("mcp[%d] (%s): http must not set command, args or env", i, name)
			}
		case mcpTransportSSE:
			return fmt.Errorf("mcp[%d] (%s): transport %q is not supported; use %q", i, name, s.Transport, mcpTransportHTTP)
		default:
			return fmt.Errorf("mcp[%d] (%s): transport must be %q or %q", i, name, mcpTransportStdio, mcpTransportHTTP)
		}
	}
	return nil
}

func validateHTTPURL(field, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) || u.Host == "" {
		return fmt.Errorf("%s must be an http(s) URL", field)
	}
	return nil
}

func (m *Manifest) validateCard() error {
	spec, _ := m.CardSpec()
	if err := cardkit.Validate(spec); err != nil {
		return err
	}
	// An id-only card cannot render without a reader, and a reader is a
	// capability. Requiring the declaration here turns "the card silently
	// shows nothing" into a manifest error at install time.
	if m.Card.DataSource != "" {
		if m.Kind != KindFrontend {
			return fmt.Errorf("card dataSource %q requires kind %q: hosted apps use readPath", m.Card.DataSource, KindFrontend)
		}
		if !m.HasCapability(CapabilityCardRead) {
			return fmt.Errorf("card dataSource %q requires capability %q", m.Card.DataSource, CapabilityCardRead)
		}
	}
	if m.Card.ReadPath != "" {
		if m.Kind != KindHosted {
			return fmt.Errorf("card readPath requires kind %q: only a hosted app has a backend to read", KindHosted)
		}
		if m.Card.DataSource != "" {
			return fmt.Errorf("card cannot set both readPath and dataSource")
		}
		if err := validateCardReadPath(m.Card.ReadPath); err != nil {
			return err
		}
	}
	return nil
}

// validateCardReadPath keeps the path a card module can ask the host to fetch
// inside its own app. The proxy already authenticates, but a card must not be
// able to reach another app or a platform route by writing "../".
func validateCardReadPath(path string) error {
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("card readPath %q must start with /", path)
	}
	if !strings.Contains(path, "{{id}}") {
		return fmt.Errorf("card readPath %q must contain {{id}}", path)
	}
	lower := strings.ToLower(path)
	for _, bad := range []string{"..", "//", "\\", "%2e", "%2f", "%5c"} {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("card readPath %q must not contain %q", path, bad)
		}
	}
	return nil
}

// CardSpec returns this app's card declaration in the form the card registry
// consumes.
func (m *Manifest) CardSpec() (cardkit.Spec, bool) {
	if m.Card == nil {
		return cardkit.Spec{}, false
	}
	attrs := make([]cardkit.Attr, 0, len(m.Card.Attributes))
	for _, a := range m.Card.Attributes {
		typ := cardkit.AttrType(a.Type)
		if typ == "" {
			typ = cardkit.AttrString
		}
		attrs = append(attrs, cardkit.Attr{Name: a.Name, Required: a.Required, Type: typ})
	}
	return cardkit.Spec{
		Tag:          m.Card.Tag,
		App:          m.ID,
		Title:        m.Card.Title,
		Fallback:     m.Card.Fallback,
		Attributes:   attrs,
		DataSource:   m.Card.DataSource,
		ReadPath:     m.Card.ReadPath,
		Kind:         string(m.Kind),
		Icon:         m.Card.Icon,
		Entry:        m.Card.Entry,
		Prompt:       m.Card.Prompt,
		PromptScope:  m.Card.PromptScope,
		Capabilities: m.Capabilities,
	}, true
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
