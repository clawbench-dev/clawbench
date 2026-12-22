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
	"unicode/utf8"

	"clawbench/internal/cardkit"
	"clawbench/internal/model"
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

	// Version 是应用自己的版本号，如 "1.0.2"。
	//
	// 可选。平台**不做任何比较**：装同名应用就是整个覆盖，不看谁是新的。
	// 写它是因为"我现在装的是哪一版"这件事本身要有个答案——详情页会显示它，
	// 应用市场那类功能将来也要靠它，但那是后来的事。
	//
	// 只校验形状（点分数字），不校验大小关系：手写清单里写 "1.0.2-beta" 这类
	// 预发布标记是合理的，而要求平台理解语义化版本就超出它的职责了。
	Version string `json:"version,omitempty"`

	// Author 是作者/发布者，用于在详情页说清"这是谁做的"。
	//
	// 自由文本：可以是名字、组织名，也可以是仓库地址。平台不解析它，也不据此
	// 做任何权限判断——**它只是展示信息，不能当成可信来源**。
	Author string `json:"author,omitempty"`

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

	// RestartOnFailure 表示进程异常退出时是否自动重启。nil 表示用默认值：
	// 带后台的应用默认开（守护是运行期应用的基本要求，不该让每个应用自己
	// 记得写），纯前端没有进程，这个字段无意义。显式写 false 才关掉。
	RestartOnFailure *bool `json:"restartOnFailure,omitempty"`

	// —— 以下字段两种形态都有意义 ——

	// Capabilities 声明这个应用要用平台哪些能力。没写的一律按"不许"处理。
	// 这是白名单，不是黑名单：新的能力加进来时，老应用自动拿不到。
	Capabilities []string `json:"capabilities,omitempty"`

	// MCP 是这个应用对外提供的 MCP 服务。装上应用，这些服务就加进平台的服务
	// 列表；卸载时随应用一起消失。它们不写进用户的配置文件，应用目录是唯一来源。
	MCP []AppMCP `json:"mcp,omitempty"`

	// Agents 是这个应用提供的专家。装上应用时，平台按这里的人设创建真专家；
	// 卸载时一起收回。技能和 MCP 只写名字，内容仍然留在应用目录里。
	Agents []AppAgent `json:"agents,omitempty"`

	// Workflows 是这个应用提供的工作流（流程）。装上应用时写成真流程
	// （workflows 表），卸载时收回；图的内容留在清单或应用目录里。
	Workflows []AppWorkflow `json:"workflows,omitempty"`

	// Entry 是 KindFrontend 的入口页面，相对应用目录解析，默认 "index.html"。
	Entry string `json:"entry,omitempty"`

	// Hidden 表示这个应用不出现在左栏的应用列表里。卡片专用应用用它：
	// 它只负责在聊天里渲染卡片，作为一个可打开的页签没有意义。
	Hidden bool `json:"hidden,omitempty"`

	// Cards 是这个应用声明的聊天卡片，**可以声明多张**。
	//
	// 两种形态都可以声明：卡片是一个同页模块，不需要进程；带后台的应用可以让
	// 模块通过 request 读自己的后端。
	//
	// 声明之后，模型按 Prompt 的格式输出标签，平台在回合结束时把标签换成卡片块，
	// 聊天里再加载这个应用的模块来渲染。卡片长什么样、点了做什么都在应用里，
	// 平台只负责"哪张卡、什么数据、能做什么"。
	//
	// JSON 里写成 `"cards": [...]`（只有这一种写法；旧的 `"card"` 单张写法
	// 已删除，带上它会被当成未知字段拒绝）。
	Cards []Card `json:"cards,omitempty"`

	// ToolRenderers 是这个应用给**自己的 MCP 工具**声明的聊天渲染，可以声明
	// 多条。一条绑定绑定一个渲染模块，模块只画正文；外壳（图标、名字、状态、
	// 耗时、折叠）由平台画。
	//
	// 与 cards[] 分两段而不是并成一段：卡片那套 tag / attributes / prompt 与
	// 工具那套 server / tools 没有交集，硬并会让一半字段变成「这条你填不了」。
	// 两段进的是同一个注册表、走同一条解析（binding 分别是 card:<tag> 与
	// tool:<server>/<tool>）。
	ToolRenderers []ToolRenderer `json:"toolRenderers,omitempty"`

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
	// Name 是服务名。会作为 ACP 的 server name 发给专家，必须稳定且唯一。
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

// AppAgent 是应用清单里声明的一个专家。
//
// 它只描述「人设」和「这个专家要用应用里的哪些工具」：名称、描述、头像、
// 提示词、技能名、MCP 名、三个工具开关。用哪个 AI 后端、哪个模型由平台在
// 安装时从默认专家复制，用户之后可以改。
type AppAgent struct {
	// ID 是应用内的稳定标识，同时拼进平台专家 id（app.<应用id>.<id>）。
	ID string `json:"id"`
	// Name 是显示名，必须全局唯一。
	Name string `json:"name"`
	// Description 是给用户看的一句话，对应专家的「专长」。
	Description string `json:"description,omitempty"`
	// Avatar 是相对应用目录的图片。不写、读不到、格式不认都退回应用图标。
	Avatar string `json:"avatar,omitempty"`
	// Welcome 是相对应用目录的 JS 模块，用来画这个专家新会话的空状态。
	// 导出 mount(root, ctx)，返回卸载函数；契约与聊天卡片一致。
	//
	// 每个专家各自声明：一个应用可以有多个专家，它们的开场白和快捷
	// 问题本来就不同。两个专家指向同一个文件也可以，模块按 ctx.agent.key
	// 区分。
	//
	// 不写就继续用平台默认的空状态卡。文件必须存在（ValidateFiles 检查），
	// 缺文件会让安装失败——静默退回默认卡会让作者以为自己的欢迎页生效了。
	Welcome string `json:"welcome,omitempty"`
	// Prompt / PromptFile 二选一：提示词正文，或相对应用目录的提示词文件。
	Prompt     string `json:"prompt,omitempty"`
	PromptFile string `json:"promptFile,omitempty"`
	// Skills 是 apps/<应用id>/skills/ 下的目录名。
	Skills []string `json:"skills,omitempty"`
	// MCP 是清单 mcp[] 里的服务名。
	MCP []string `json:"mcp,omitempty"`
	// Tools 是三个工具开关。不写 = 三个都关。
	Tools *AppAgentTools `json:"tools,omitempty"`
}

// AppAgentTools 是应用给专家声明的三个工具开关。
//
// 只对内置专家生效；外部 CLI 的工具是它自己带的，平台静默忽略。exec 包含
// write 和 read，write 包含 read，和内置专家的 ToolPolicy 规则一致。
type AppAgentTools struct {
	Read  bool `json:"read,omitempty"`
	Write bool `json:"write,omitempty"`
	Exec  bool `json:"exec,omitempty"`
}

// 呈现方式（presentation）：同一个渲染模块可以画成两种外形，选哪一种写在
// 声明里（清单条目 / 内置表条目），模块本身不知道自己是哪种。
//
// 默认值按绑定类型给：卡片缺省 inline，工具缺省 expand。
const (
	// PresentationInline 是标题条 + 正文，直接跟在消息流里。
	PresentationInline = "inline"
	// PresentationExpand 是一行胶囊，点开后在抽屉里看正文。
	PresentationExpand = "expand"
)

func validPresentation(p string) bool {
	return p == "" || p == PresentationInline || p == PresentationExpand
}

// normalizePresentation 把没写的呈现方式补成该绑定类型的缺省值。
func normalizePresentation(p, def string) string {
	if p == "" {
		return def
	}
	return p
}

// ToolRenderer 是这个应用给某个 MCP 服务下的工具声明的渲染。
//
// 清单说「绑到谁、怎么呈现」，模块说「正文长什么样」：模块里没有匹配字段，
// 改匹配条件不用改 JS。
type ToolRenderer struct {
	// Server 是 mcp[] 里的服务名，必填。
	Server string `json:"server"`
	// Tools 是要绑定的工具名。留空或 ["*"] 表示这个服务下的所有工具；
	// 同一个 server 下 "*" 与点名不能并存。
	Tools []string `json:"tools,omitempty"`
	// Entry 是渲染模块，相对应用目录，默认 "tool.js"。
	Entry string `json:"entry,omitempty"`
	// Presentation 是呈现方式："inline" 或 "expand"，缺省 "expand"。
	Presentation string `json:"presentation,omitempty"`
}

// EntryFile 返回渲染模块的路径，默认 tool.js。
func (t ToolRenderer) EntryFile() string {
	if t.Entry == "" {
		return "tool.js"
	}
	return t.Entry
}

// toolNames 把 Tools 归一成绑定要展开的工具名列表：留空或 ["*"] 都是整个
// 服务（["*"]）。
func (t ToolRenderer) toolNames() []string {
	if len(t.Tools) == 0 {
		return []string{"*"}
	}
	for _, tool := range t.Tools {
		if tool == "*" {
			return []string{"*"}
		}
	}
	out := make([]string, 0, len(t.Tools))
	out = append(out, t.Tools...)
	return out
}

// Bindings 把这条声明展开成它声明的绑定：整个服务是 tool:<server>/*，
// 点名工具各写一条 tool:<server>/<tool>。
func (t ToolRenderer) Bindings() []string {
	names := t.toolNames()
	out := make([]string, 0, len(names))
	for _, tool := range names {
		out = append(out, ToolBinding(t.Server, tool))
	}
	return out
}

// AppWorkflow 是清单里声明的一条工作流。
//
// 它和 AppAgent 同一套归属：装上应用写成 workflows 表里的真流程，id 是
// app.<应用id>.<id>，用户能在流程列表里看到并直接运行；升级时按清单覆盖，
// 卸载时收回。与智能体不同的是流程**只读**：它属于应用，用户要改就复制一份。
type AppWorkflow struct {
	// ID 是应用内的稳定标识，同时拼进平台流程 id（app.<应用id>.<id>）。
	ID string `json:"id"`
	// Name 是流程显示名。
	Name string `json:"name"`
	// Description 是给用户看的一句话。
	Description string `json:"description,omitempty"`
	// File / Graph 二选一：图 JSON 的文件（相对应用目录），或内联对象。
	// 图 JSON 与工作流编辑器保存的格式一致：{"version":1,"nodes":[...],"edges":[...]}。
	File  string          `json:"file,omitempty"`
	Graph json.RawMessage `json:"graph,omitempty"`
}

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
	// Presentation 是这张卡片的呈现方式："inline"（缺省，标题条 + 正文）或
	// "expand"（一行胶囊，点开才看正文）。与工具的缺省相反：卡片本来就是
	// 内联在消息里的。
	Presentation string `json:"presentation,omitempty"`
	// IDField 是 details 里表示记录 id 的字段，默认 "id"。
	IDField string `json:"idField,omitempty"`
	// ReadPath 是带后台应用按 id 取卡片数据的相对路径模板，如
	// "/api/todos/{{id}}"。设置后卡片模块的 readCard() 会通过平台代理请求
	// 应用自己的后端；纯前端应用没有后端，改用 DataSource。
	ReadPath string `json:"readPath,omitempty"`
	// Demo 是应用详情页预览这张卡片时用的样例数据。
	//
	// 它只影响详情页的"看一眼长什么样"，不影响聊天：聊天里的数据始终来自
	// 模型输出的标签和真实后端。没有它，详情页只能用属性默认值猜一个样例，
	// 靠 readPath 取数的卡片会停在"加载失败"。
	Demo *CardDemo `json:"demo,omitempty"`
}

// CardDemo 是一张卡片的预览样例。
//
// Attributes 是样例卡片携带的数据（也就是聊天里模型会写的 data），值是
// JSON 值而不是字符串：声明成 number 的属性就写 3，预览模块拿到的
// ctx.data 与聊天里那份一模一样，不用再按类型猜回去。
// Data 是 readCard() 在预览里返回的数据。带 readPath/dataSource 的卡片
// 必须给 Data，否则模块拿不到记录，只能显示自己的失败态。
type CardDemo struct {
	Attributes map[string]json.RawMessage `json:"attributes,omitempty"`
	Data       json.RawMessage            `json:"data,omitempty"`
}

// CardAttribute 声明一个标签属性。
type CardAttribute struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
	Type     string `json:"type,omitempty"`
	// Min / Max 是 number 属性的取值范围（含端点，可选；不写就是那一侧无限制）。
	// number 本身就是「JSON 整数」：编号写 min: 1、计数写 min: 0，类型不再默认
	// 要求正数——编号和计数是同一种整数，差别只在边界。
	Min *int `json:"min,omitempty"`
	Max *int `json:"max,omitempty"`
}

// toKit 把一条清单属性转成卡片注册表校验要的形状。type 省略按 string 走
// （与 chat 载荷里 validateData 的 default 分支同一条规则）。
func (a CardAttribute) toKit() cardkit.Attr {
	typ := cardkit.AttrType(a.Type)
	if typ == "" {
		typ = cardkit.AttrString
	}
	return cardkit.Attr{Name: a.Name, Required: a.Required, Type: typ, Min: a.Min, Max: a.Max}
}

// 应用 id 允许的字符。刻意收窄到小写+数字+连字符：id 同时是目录名、
// 路由片段和令牌里的一个字段，放宽任何一个字符都要在三个地方同时防注入。
var idPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// versionPattern 是版本号允许的形状：点分数字，可带预发布和构建标记。
//
// 刻意**不**追求完整的语义化版本规范：第几段有多少位、预发布怎么排序，对
// "显示给人看"都没有意义。挡住的只是明显写错的东西——空串、纯文字、带空格。
var versionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*([-+][0-9A-Za-z.-]+)?$`)

// Validate 校验清单是否可用。返回的错误是给用户看的，要说清哪个字段不对。
// Supervised reports whether the supervisor should restart this app after an
// unexpected exit. Hosted apps default to true; an explicit false opts out.
func (m *Manifest) Supervised() bool {
	if m.Kind != KindHosted {
		return false
	}
	if m.RestartOnFailure == nil {
		return true
	}
	return *m.RestartOnFailure
}

func (m *Manifest) Validate() error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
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
	if err := m.normalizeMetadata(); err != nil {
		return err
	}

	if err := m.validateKindFields(); err != nil {
		return err
	}

	if m.Hidden && len(m.Cards) == 0 {
		return fmt.Errorf("hidden requires a card declaration: a hidden app with no card is unreachable")
	}

	if err := m.validateCapabilities(); err != nil {
		return err
	}

	if len(m.Cards) > 0 {
		if err := m.validateCards(); err != nil {
			return err
		}
	}

	if len(m.ToolRenderers) > 0 {
		if err := m.validateToolRenderers(); err != nil {
			return err
		}
	}

	if err := m.validateOutbound(); err != nil {
		return err
	}

	if err := m.validateAgents(); err != nil {
		return err
	}

	if err := m.validateWorkflows(); err != nil {
		return err
	}

	if err := m.validateMCP(); err != nil {
		return err
	}

	// 「谁能声明什么」只问 canDeclare 这一个函数。放在最后：它要看 mcp[]
	// 里的服务名，先让 validateMCP 把形状校验完。
	return m.checkDeclarations()
}

// checkDeclarations 用 canDeclare 复核清单里声明的每一条绑定。
//
// 清单校验与注册表入口（registry.go 的 Reload）各调一次：两个入口必须问
// 同一个函数，不能一边放行一边拒绝。
func (m *Manifest) checkDeclarations() error {
	source := m.declSource()
	for i, c := range m.Cards {
		if err := canDeclare(source, CardBinding(c.Tag)); err != nil {
			return fmt.Errorf("cards[%d] (%s): %w", i, c.Tag, err)
		}
	}
	for i, tr := range m.ToolRenderers {
		for _, binding := range tr.Bindings() {
			if err := canDeclare(source, binding); err != nil {
				return fmt.Errorf("toolRenderers[%d] (%s): %w", i, toolRendererLabel(tr), err)
			}
		}
	}
	return nil
}

// validateToolRenderers 校验工具渲染声明。
//
// 这里的每一条都是「装的时候报错比聊天气泡空着好」：清单是人手写的，写错了
// 却静默忽略，作者会以为自己的渲染模块没加载到。
func (m *Manifest) validateToolRenderers() error { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	// claimed 记下每个 server 上已经被哪一条声明占用：键是工具名，"*" 表示
	// 整个服务。同一个 (server, tool) 两条声明都命中时，用哪一条取决于遍历
	// 顺序（map 随机），现象是「有时生效有时不生效」。
	claimed := make(map[string]map[string]int, len(m.ToolRenderers))
	for i := range m.ToolRenderers {
		tr := &m.ToolRenderers[i]
		tr.Server = strings.TrimSpace(tr.Server)
		if tr.Server == "" {
			return fmt.Errorf("toolRenderers[%d]: server is required", i)
		}
		field := fmt.Sprintf("toolRenderers[%d] (%s)", i, toolRendererLabel(*tr))
		if err := validateModuleEntry(field, tr.Entry, "tool.js"); err != nil {
			return err
		}
		if !validPresentation(tr.Presentation) {
			return fmt.Errorf("%s: presentation %q is invalid (use %q or %q)", field, tr.Presentation, PresentationInline, PresentationExpand)
		}

		wildcard := len(tr.Tools) == 0
		for j, tool := range tr.Tools {
			if strings.TrimSpace(tool) == "" {
				return fmt.Errorf("%s: tools[%d] must not be empty", field, j)
			}
			if tool == "*" {
				if len(tr.Tools) > 1 {
					return fmt.Errorf("%s: tools must be [\"*\"] on its own or named tools, not both", field)
				}
				wildcard = true
			}
		}

		if claimed[tr.Server] == nil {
			claimed[tr.Server] = make(map[string]int, len(tr.Tools))
		}
		serverClaimed := claimed[tr.Server]

		if wildcard {
			if prev, ok := serverClaimed["*"]; ok {
				return fmt.Errorf("%s: server %q is already declared as a whole by toolRenderers[%d]", field, tr.Server, prev)
			}
			// 点名先出现、通配后出现：整个 server 已被这一条通配合法地占了。
			for tool, prev := range serverClaimed {
				return fmt.Errorf("%s: server %q already has tool %q declared by toolRenderers[%d]; * cannot be combined with named tools", field, tr.Server, tool, prev)
			}
			serverClaimed["*"] = i
			continue
		}

		if prev, ok := serverClaimed["*"]; ok {
			return fmt.Errorf("%s: server %q is already covered by the wildcard in toolRenderers[%d]", field, tr.Server, prev)
		}
		for _, tool := range tr.Tools {
			if prev, ok := serverClaimed[tool]; ok {
				if prev == i {
					return fmt.Errorf("%s: tool %q is listed twice", field, tool)
				}
				return fmt.Errorf("%s: tool %s/%s is already declared by toolRenderers[%d]", field, tr.Server, tool, prev)
			}
			serverClaimed[tool] = i
		}
	}
	return nil
}

// toolRendererLabel 是报错里定位「第几条、绑的是谁」的简写：acme/deploy 或
// acme/*。
func toolRendererLabel(t ToolRenderer) string {
	tools := "*"
	if len(t.Tools) > 0 {
		tools = strings.Join(t.Tools, ",")
	}
	return t.Server + "/" + tools
}

// normalizeMetadata validates and trims the free-text fields (name, version,
// author) that every app carries.
func (m *Manifest) normalizeMetadata() error {
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("name is required")
	}
	// 版本号：可选，写了就得像个版本号。空格是最常见的误输入（"1.0.0 "），
	// 那种值在详情页上看着正常，实际却对不上任何东西。
	if v := strings.TrimSpace(m.Version); v != "" {
		if !versionPattern.MatchString(v) {
			return fmt.Errorf("version %q is invalid: use numbers separated by dots, e.g. \"1.0.2\"", m.Version)
		}
		m.Version = v
	}
	// 作者：可选，只去掉首尾空白。长度挡一下，免得一篇文章塞进清单。
	if a := strings.TrimSpace(m.Author); a != "" {
		if len([]rune(a)) > 200 {
			return fmt.Errorf("author is too long: keep it under 200 characters")
		}
		m.Author = a
	}
	return nil
}

// validateCapabilities rejects capability names that are not in the table.
// 写错一个字母时，应用会在第一次调用才 403；这里在装的时候就报出来，并告诉
// 它有哪些可选。
func (m *Manifest) validateCapabilities() error {
	for _, name := range m.Capabilities {
		if !IsKnownCapability(name) {
			return fmt.Errorf("capabilities: %q is unknown (known: %s)", name, strings.Join(KnownCapabilities(), ", "))
		}
	}
	return nil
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
// 名字必须唯一：它同时是发给专家的 server name 和去重键，两条同名服务会让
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

// agentKeyPattern 是应用内专家 id 的规则。比应用 id 短：它会被拼进
// app.<应用id>.<key>，而专家 id 的总长度上限是 128。
var agentKeyPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?$`)

const (
	maxAppAgents           = 20
	MaxAppAgentPromptBytes = 32 * 1024
	// MaxAppAgentWelcomeBytes 是欢迎模块的大小上限。它是一段要跑在聊天首屏
	// 的脚本，不是数据文件；超过这个量级多半是把别的东西打包进来了。
	MaxAppAgentWelcomeBytes = 256 * 1024
	maxAgentDescRunes       = 512
	maxAgentNameRunes       = 64
)

// validateAgents checks the persona declarations. File existence is checked
// separately in ValidateFiles: this function must stay pure so it can run on a
// manifest before the app directory exists (archive staging).
func (m *Manifest) validateAgents() error {
	if len(m.Agents) > maxAppAgents {
		return fmt.Errorf("agents: at most %d agents per app", maxAppAgents)
	}

	mcpNames := make(map[string]bool, len(m.MCP))
	for _, s := range m.MCP {
		mcpNames[s.Name] = true
	}
	seenID := make(map[string]bool, len(m.Agents))
	seenName := make(map[string]bool, len(m.Agents))

	for i := range m.Agents {
		if err := validateAgent(i, &m.Agents[i], mcpNames, seenID, seenName); err != nil {
			return err
		}
	}
	return nil
}

// validateAgent checks one persona declaration and records its id and name in
// the per-manifest sets used for duplicate detection.
func validateAgent(i int, a *AppAgent, mcpNames, seenID, seenName map[string]bool) error {
	field := fmt.Sprintf("agents[%d]", i)

	if !agentKeyPattern.MatchString(a.ID) {
		return fmt.Errorf("%s: id %q is invalid: lowercase letters, digits and hyphens, 1-48 chars, not starting or ending with a hyphen", field, a.ID)
	}
	if seenID[a.ID] {
		return fmt.Errorf("%s: id %q is duplicated", field, a.ID)
	}
	seenID[a.ID] = true

	name := strings.TrimSpace(a.Name)
	if name == "" {
		return fmt.Errorf("%s (%s): name is required", field, a.ID)
	}
	if utf8.RuneCountInString(name) > maxAgentNameRunes {
		return fmt.Errorf("%s (%s): name is longer than %d characters", field, a.ID, maxAgentNameRunes)
	}
	if seenName[name] {
		return fmt.Errorf("%s: name %q is duplicated inside this app", field, name)
	}
	seenName[name] = true

	if utf8.RuneCountInString(a.Description) > maxAgentDescRunes {
		return fmt.Errorf("%s (%s): description is longer than %d characters", field, a.ID, maxAgentDescRunes)
	}

	if err := validateAgentPrompt(field, a); err != nil {
		return err
	}
	if err := validateAgentAssets(field, a); err != nil {
		return err
	}
	for _, name := range a.MCP {
		if !mcpNames[name] {
			return fmt.Errorf("%s (%s): mcp %q is not declared in this app's mcp list", field, a.ID, name)
		}
	}
	return nil
}

// validateAgentPrompt enforces "exactly one of prompt and promptFile" plus the
// size and injection guards on an inline prompt.
func validateAgentPrompt(field string, a *AppAgent) error {
	hasPrompt := strings.TrimSpace(a.Prompt) != ""
	hasFile := strings.TrimSpace(a.PromptFile) != ""
	if hasPrompt == hasFile {
		return fmt.Errorf(`%s (%s): declare exactly one of "prompt" and "promptFile"`, field, a.ID)
	}
	if hasPrompt {
		if len(a.Prompt) > MaxAppAgentPromptBytes {
			return fmt.Errorf("%s (%s): prompt is larger than 32KB", field, a.ID)
		}
		if model.PromptLooksLikeOverride(a.Prompt) {
			return fmt.Errorf("%s (%s): prompt tries to override the platform instructions", field, a.ID)
		}
	}
	if hasFile && !safeAppRelPath(a.PromptFile) {
		return fmt.Errorf("%s (%s): promptFile %q must be a relative path inside the app", field, a.ID, a.PromptFile)
	}
	return nil
}

// validateAgentAssets checks the avatar, welcome module and skill paths stay
// inside the app.
func validateAgentAssets(field string, a *AppAgent) error {
	if a.Avatar != "" && !safeAppRelPath(a.Avatar) {
		return fmt.Errorf("%s (%s): avatar %q must be a relative path inside the app", field, a.ID, a.Avatar)
	}
	if a.Welcome != "" && !safeAppRelPath(a.Welcome) {
		return fmt.Errorf("%s (%s): welcome %q must be a relative path inside the app", field, a.ID, a.Welcome)
	}
	for _, skill := range a.Skills {
		if !safeAppRelPath(skill) {
			return fmt.Errorf("%s (%s): skill %q is not a valid directory name", field, a.ID, skill)
		}
	}
	return nil
}

// workflowKeyPattern 与 agentKeyPattern 共用一条规则（见上），单独起名是为了
// 校验报错时说清是哪一类。
const (
	maxAppWorkflows      = 20
	maxWorkflowNameRunes = 64
	maxWorkflowDescRunes = 512
	MaxAppWorkflowBytes  = 256 * 1024
)

// validateWorkflows checks the workflow declarations. Graph semantics (nodes,
// edges, reachability) are validated by the workflow plugin at sync time — this
// function must stay pure so it can run before the app directory exists.
func (m *Manifest) validateWorkflows() error {
	if len(m.Workflows) > maxAppWorkflows {
		return fmt.Errorf("workflows: at most %d workflows per app", maxAppWorkflows)
	}
	seenID := make(map[string]bool, len(m.Workflows))
	for i := range m.Workflows {
		w := &m.Workflows[i]
		field := fmt.Sprintf("workflows[%d]", i)
		if !agentKeyPattern.MatchString(w.ID) {
			return fmt.Errorf("%s: id %q is invalid: lowercase letters, digits and hyphens, 1-48 chars, not starting or ending with a hyphen", field, w.ID)
		}
		if seenID[w.ID] {
			return fmt.Errorf("%s: id %q is duplicated", field, w.ID)
		}
		seenID[w.ID] = true

		name := strings.TrimSpace(w.Name)
		if name == "" {
			return fmt.Errorf("%s (%s): name is required", field, w.ID)
		}
		if utf8.RuneCountInString(name) > maxWorkflowNameRunes {
			return fmt.Errorf("%s (%s): name is longer than %d characters", field, w.ID, maxWorkflowNameRunes)
		}
		if utf8.RuneCountInString(w.Description) > maxWorkflowDescRunes {
			return fmt.Errorf("%s (%s): description is longer than %d characters", field, w.ID, maxWorkflowDescRunes)
		}

		hasFile := strings.TrimSpace(w.File) != ""
		hasGraph := len(w.Graph) > 0 && string(w.Graph) != "null"
		if hasFile == hasGraph {
			return fmt.Errorf(`%s (%s): declare exactly one of "file" and "graph"`, field, w.ID)
		}
		if hasFile && !safeAppRelPath(w.File) {
			return fmt.Errorf("%s (%s): file %q must be a relative path inside the app", field, w.ID, w.File)
		}
		if hasGraph {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(w.Graph, &obj); err != nil || obj == nil {
				return fmt.Errorf("%s (%s): graph must be a JSON object", field, w.ID)
			}
		}
	}
	return nil
}

// ValidateFiles checks the things that need the app directory: the prompt file
// exists and is readable, every declared skill directory has a SKILL.md, and the
// welcome module really exists. Avatar problems are deliberately not errors —
// an unreadable avatar falls back to the app icon, and decoration must not block
// an install.
func (m *Manifest) ValidateFiles(appDir string) error {
	for i := range m.Agents {
		if err := validateAgentFiles(i, &m.Agents[i], appDir); err != nil {
			return err
		}
	}
	for i := range m.Workflows {
		if err := validateWorkflowFiles(i, &m.Workflows[i], appDir); err != nil {
			return err
		}
	}
	return nil
}

// validateWorkflowFiles checks a workflow's graph file: it exists inside the
// app, is a regular file, fits the size cap and parses as a JSON object.
func validateWorkflowFiles(i int, w *AppWorkflow, appDir string) error {
	if strings.TrimSpace(w.File) == "" {
		return nil
	}
	p, err := ResolveExistingPath(appDir, w.File)
	if err != nil {
		return fmt.Errorf("workflows[%d] (%s): file: %w", i, w.ID, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("workflows[%d] (%s): file: %w", i, w.ID, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("workflows[%d] (%s): file %q is not a file", i, w.ID, w.File)
	}
	if st.Size() > MaxAppWorkflowBytes {
		return fmt.Errorf("workflows[%d] (%s): file is larger than 256KB", i, w.ID)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("workflows[%d] (%s): read file: %w", i, w.ID, err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return fmt.Errorf("workflows[%d] (%s): file must contain a JSON object", i, w.ID)
	}
	return nil
}

// validateAgentFiles checks the files one agent references.
func validateAgentFiles(i int, a *AppAgent, appDir string) error {
	if err := validateAgentPromptFile(i, a, appDir); err != nil {
		return err
	}
	for _, skill := range a.Skills {
		p := filepath.Join(appDir, "skills", skill, "SKILL.md")
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			return fmt.Errorf("agents[%d] (%s): skill %q has no SKILL.md", i, a.ID, skill)
		}
	}
	// The welcome module is functional, not decoration: a declared but missing
	// file would silently fall back to the default card and the author would
	// think their page works. Fail the install instead.
	if a.Welcome != "" {
		return validateAgentWelcomeFile(i, a, appDir)
	}
	return nil
}

// validateAgentPromptFile checks the prompt file's size, encoding and override
// guard.
func validateAgentPromptFile(i int, a *AppAgent, appDir string) error {
	if a.PromptFile == "" {
		return nil
	}
	p, err := ResolveExistingPath(appDir, a.PromptFile)
	if err != nil {
		return fmt.Errorf("agents[%d] (%s): promptFile: %w", i, a.ID, err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("agents[%d] (%s): read promptFile: %w", i, a.ID, err)
	}
	if len(data) > MaxAppAgentPromptBytes {
		return fmt.Errorf("agents[%d] (%s): promptFile is larger than 32KB", i, a.ID)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("agents[%d] (%s): promptFile is not UTF-8", i, a.ID)
	}
	if model.PromptLooksLikeOverride(string(data)) {
		return fmt.Errorf("agents[%d] (%s): promptFile tries to override the platform instructions", i, a.ID)
	}
	return nil
}

// validateAgentWelcomeFile checks that the declared welcome module is a regular
// file inside the app and small enough to be a module rather than a bundle.
func validateAgentWelcomeFile(i int, a *AppAgent, appDir string) error {
	p, err := ResolveExistingPath(appDir, a.Welcome)
	if err != nil {
		return fmt.Errorf("agents[%d] (%s): welcome: %w", i, a.ID, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("agents[%d] (%s): welcome module: %w", i, a.ID, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("agents[%d] (%s): welcome %q is not a file", i, a.ID, a.Welcome)
	}
	if st.Size() > MaxAppAgentWelcomeBytes {
		return fmt.Errorf("agents[%d] (%s): welcome module is larger than 256KB", i, a.ID)
	}
	return nil
}

// safeAppRelPath keeps a declared path inside the app directory. It rejects
// absolute paths, Windows separators, empty segments and "..".
func safeAppRelPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || filepath.IsAbs(p) || strings.Contains(p, "\\") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validateHTTPURL(field, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) || u.Host == "" {
		return fmt.Errorf("%s must be an http(s) URL", field)
	}
	return nil
}

func (m *Manifest) validateCards() error {
	for i := range m.Cards {
		c := &m.Cards[i]
		// 模块路径不许跳出应用目录：清单字段以前没做这项校验（install.go 的
		// safeArchiveName 只管压缩包条目名），一个 "../other/card.js" 就能让
		// 这张卡加载别的目录里的脚本。工具的 entry 走同一个检查。
		if err := validateModuleEntry(fmt.Sprintf("cards[%d] (%s)", i, c.Tag), c.Entry, "card.js"); err != nil {
			return err
		}
		spec := m.cardSpecOf(*c)
		// 报错要能定位到是哪一张：一个应用可以声明好几张，只说"卡片不合法"
		// 等于让作者自己挨个试。
		if err := cardkit.Validate(spec); err != nil {
			return fmt.Errorf("cards[%d] (%s): %w", i, c.Tag, err)
		}
		if err := validateCardDemo(*c); err != nil {
			return fmt.Errorf("cards[%d] (%s): %w", i, c.Tag, err)
		}
		// An id-only card cannot render without a reader, and a reader is a
		// capability. Requiring the declaration here turns "the card silently
		// shows nothing" into a manifest error at install time.
		if c.DataSource != "" {
			if m.Kind != KindFrontend {
				return fmt.Errorf("cards[%d] dataSource %q requires kind %q: hosted apps use readPath", i, c.DataSource, KindFrontend)
			}
			if !m.HasCapability(CapabilityCardRead) {
				return fmt.Errorf("cards[%d] dataSource %q requires capability %q", i, c.DataSource, CapabilityCardRead)
			}
		}
		if c.ReadPath != "" {
			if m.Kind != KindHosted {
				return fmt.Errorf("cards[%d] readPath requires kind %q: only a hosted app has a backend to read", i, KindHosted)
			}
			if c.DataSource != "" {
				return fmt.Errorf("cards[%d] cannot set both readPath and dataSource", i)
			}
			if err := validateCardReadPath(c.ReadPath); err != nil {
				return fmt.Errorf("cards[%d]: %w", i, err)
			}
		}
	}

	// 标签名是模型侧的全局命名空间：同一份清单里重名，两张卡会互相覆盖，
	// 而且现象是"其中一张永远不出现"，极难排查。
	seen := make(map[string]int, len(m.Cards))
	for i, c := range m.Cards {
		if prev, dup := seen[c.Tag]; dup {
			return fmt.Errorf("cards[%d] and cards[%d] share the tag %q", prev, i, c.Tag)
		}
		seen[c.Tag] = i
	}
	return nil
}

// validateCardDemo 检查预览样例和声明的属性对得上。
//
// 样例是给详情页直接渲染的，写错了不会有人当场发现：页面只是显示一个空卡片，
// 作者会以为"卡片模块没加载"。在安装时校验，错误就能指到哪张卡、哪个属性。
//
// 值的判定不在这里另写一份：走 cardkit.ValidateAttrValue —— 与聊天载荷
// 同一个实现（类型 + 声明的 min/max 边界）。这里负责的是「样例字段名对不对、
// 必填项在不在」这层清单自己的规则。
func validateCardDemo(c Card) error {
	if c.Demo == nil {
		return nil
	}
	declared := make(map[string]CardAttribute, len(c.Attributes))
	for _, a := range c.Attributes {
		declared[a.Name] = a
	}
	for name, value := range c.Demo.Attributes {
		attr, ok := declared[name]
		if !ok {
			return fmt.Errorf("demo.attributes.%s is not a declared attribute", name)
		}
		if err := validateDemoValue(name, attr, value); err != nil {
			return err
		}
	}
	for _, a := range c.Attributes {
		if !a.Required {
			continue
		}
		if _, ok := c.Demo.Attributes[a.Name]; !ok {
			return fmt.Errorf("demo.attributes.%s is required", a.Name)
		}
	}
	return nil
}

// validateDemoValue checks one preview value against the declared attribute —
// the same rule set a chat payload runs (cardkit.ValidateAttrValue): a number is
// a JSON integer within its declared bounds, a string is a JSON string.
func validateDemoValue(name string, attr CardAttribute, value json.RawMessage) error {
	if err := cardkit.ValidateAttrValue(attr.toKit(), value); err != nil {
		return fmt.Errorf("demo.attributes.%s %w", name, err)
	}
	return nil
}

// validateModuleEntry 检查一条清单里的渲染模块路径：必须留在应用目录里
// （不许绝对路径、不许 .. 跳出），且是一个 .js 模块。留空即用缺省文件名。
func validateModuleEntry(field, entry, def string) error {
	p := entry
	if p == "" {
		p = def
	}
	if !safeAppRelPath(p) {
		return fmt.Errorf("%s: entry %q must be a relative path inside the app", field, entry)
	}
	if !strings.HasSuffix(p, ".js") {
		return fmt.Errorf("%s: entry %q must be a .js module", field, entry)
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
func (m *Manifest) CardSpecs() []cardkit.Spec {
	if len(m.Cards) == 0 {
		return nil
	}
	out := make([]cardkit.Spec, 0, len(m.Cards))
	for _, c := range m.Cards {
		out = append(out, m.cardSpecOf(c))
	}
	return out
}

// CardSpec 是只关心"这应用有没有卡片"的调用方的便利方法：返回第一张。
// 需要全部时用 CardSpecs。
func (m *Manifest) CardSpec() (cardkit.Spec, bool) {
	specs := m.CardSpecs()
	if len(specs) == 0 {
		return cardkit.Spec{}, false
	}
	return specs[0], true
}

// cardSpecOf 把一条声明转成卡片注册表要的形状。
func (m *Manifest) cardSpecOf(c Card) cardkit.Spec {
	attrs := make([]cardkit.Attr, 0, len(c.Attributes))
	for _, a := range c.Attributes {
		attrs = append(attrs, a.toKit())
	}
	return cardkit.Spec{
		Tag:        c.Tag,
		App:        m.ID,
		Title:      c.Title,
		Fallback:   c.Fallback,
		Attributes: attrs,
		DataSource: c.DataSource,
		ReadPath:   c.ReadPath,
		Kind:       string(m.Kind),
		Icon:       c.Icon,
		Entry:      c.Entry,
		// 卡片的呈现方式缺省是 inline（与工具的缺省 expand 相反）。
		Presentation: normalizePresentation(c.Presentation, PresentationInline),
		Prompt:       c.Prompt,
		PromptScope:  c.PromptScope,
		Capabilities: m.Capabilities,
	}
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
	if err := m.ValidateFiles(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return &m, nil
}
