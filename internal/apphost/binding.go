package apphost

import (
	"fmt"
	"strings"

	"clawbench/internal/cardkit"
)

// # 渲染绑定（binding）
//
// 一条绑定是一个短字符串，写法有三种：
//
//	card:<tag>             模型写的卡片（应用清单 cards[]）
//	tool:<server>/<tool>   某个 MCP 服务下的工具（应用清单 toolRenderers[]）
//	tool:<server>/*        该服务下所有工具
//	tool:<内置工具名>       平台自带工具（Bash、Edit…）
//
// 构造与解析都只在本文件：清单校验、注册表与清单接口发出去的 binding 必须
// 处处对得上，各写一份迟早会漂。
const (
	bindingKindCard = "card"
	bindingKindTool = "tool"
)

// Binding 是一条解析后的绑定。
type Binding struct {
	// Kind 是 "card" 或 "tool"。
	Kind string
	// Tag 是 card:<tag> 的标签名。
	Tag string
	// Server 是 tool:<server>/<tool> 的服务名。
	//
	// 裸工具名（tool:Bash）解析成空串：它属于内置工具的写法，不属于任何
	// 应用声明的服务。canDeclare 的规则照样认它（空串不在任何 mcp[] 里）。
	Server string
	// Tool 是工具名；"*" 表示这个服务下的所有工具。
	Tool string
}

// String 把 Binding 写回规范写法。
func (b Binding) String() string {
	if b.Kind == bindingKindCard {
		return CardBinding(b.Tag)
	}
	if b.Server == "" {
		return bindingKindTool + ":" + b.Tool
	}
	return ToolBinding(b.Server, b.Tool)
}

// CardBinding 构造一条卡片绑定。
func CardBinding(tag string) string { return bindingKindCard + ":" + tag }

// ToolBinding 构造一条工具绑定。tool 为空或 "*" 时写成 server 通配。
func ToolBinding(server, tool string) string {
	tool = strings.TrimSpace(tool)
	if tool == "" || tool == "*" {
		tool = "*"
	}
	return bindingKindTool + ":" + server + "/" + tool
}

// ParseBinding 解析一条绑定字符串。
//
// 只检查语法（前缀、分隔符、非空片段），不检查「谁能声明什么」——那是
// canDeclare 的事。所以 tool:Bash（内置工具）在这里是一条合法绑定，不是
// 解析错误：拒绝它的是声明期规则，不是语法。
func ParseBinding(binding string) (Binding, error) {
	kind, rest, ok := strings.Cut(strings.TrimSpace(binding), ":")
	if !ok || rest == "" {
		return Binding{}, fmt.Errorf("binding %q is invalid: expect card:<tag> or tool:<server>/<tool>", binding)
	}
	switch kind {
	case bindingKindCard:
		return Binding{Kind: bindingKindCard, Tag: rest}, nil
	case bindingKindTool:
		server, tool, hasSlash := strings.Cut(rest, "/")
		if !hasSlash {
			// 裸工具名：平台内置工具（Bash、Edit…）。
			return Binding{Kind: bindingKindTool, Tool: rest}, nil
		}
		if server == "" || tool == "" || strings.Contains(tool, "/") {
			return Binding{}, fmt.Errorf("binding %q is invalid: expect tool:<server>/<tool> or tool:<name>", binding)
		}
		return Binding{Kind: bindingKindTool, Server: server, Tool: tool}, nil
	default:
		return Binding{}, fmt.Errorf("binding %q is invalid: expect card:<tag> or tool:<server>/<tool>", binding)
	}
}

// declSource 是一条声明的来源：应用 id（或内置表），以及它自己声明的卡片
// 标签与 MCP 服务名。
type declSource struct {
	// app 是应用 id，或内置表的 cardkit.BuiltinApp。
	app string
	// builtin 表示这份来源是平台内置表。用显式布尔而不是比较 app 字符串：
	// 应用 id 允许叫 "builtin"，不能让它因此拿到内置表的声明权。
	builtin bool
	// cards 是这个来源声明的卡片标签。
	cards []string
	// mcps 是这个来源声明的 MCP 服务名。
	mcps []string
}

// builtinSource 是平台内置表的声明来源：它的卡片规格就是内置表本身。
//
// 内置工具的 tool: 绑定由前端内置渲染表声明（Go 侧没有那份表），所以这里
// 只为内置卡片规格提供 tag 名单；内置源是平台自己，不需要防越权。
func builtinSource() declSource {
	tags := make([]string, 0, 4)
	for _, s := range cardkit.BuiltinAll() {
		tags = append(tags, s.Tag)
	}
	return declSource{app: cardkit.BuiltinApp, builtin: true, cards: tags}
}

// declSource 把这份清单变成 canDeclare 要看的来源：它自己声明的卡片标签与
// MCP 服务名。
func (m *Manifest) declSource() declSource {
	cards := make([]string, 0, len(m.Cards))
	for _, c := range m.Cards {
		cards = append(cards, c.Tag)
	}
	mcps := make([]string, 0, len(m.MCP))
	for _, s := range m.MCP {
		mcps = append(mcps, strings.TrimSpace(s.Name))
	}
	return declSource{app: m.ID, cards: cards, mcps: mcps}
}

// canDeclare 是「谁能声明什么」的唯一规则点。今天的两条规则：
//
//  1. card:<tag> 的 tag 必须是这个来源自己声明的（应用的 cards[]；或内置表
//     里那条）；
//  2. tool:<server>/<tool>（以及 tool:<server>/*）的 server 必须在这个应用
//     的 mcp[] 里。
//
// **这是一道声明期检查，不是语法/类型限制。** tool:Bash 是一条合法绑定：
// ParseBinding、注册表、宿主照常认它；今天应用声明它被拒，只是因为内置
// 工具名不在任何应用的 mcp[] 里（裸名解析成 Server == ""，走同一条规则
// 被拒——不是另写一句 `if isBuiltinTool(...)`）。将来要放开（让用户允许
// 某个应用覆盖内置工具的渲染），只改这一个函数并加一个用户开关；绑定
// 写法、解析器、注册表 API 与宿主一行都不用动。请勿为「今天还用不了」
// 把它写成类型限制或语法层的收窄。
func canDeclare(source declSource, binding string) error {
	b, err := ParseBinding(binding)
	if err != nil {
		return err
	}
	if source.builtin {
		if b.Kind == bindingKindCard && !containsString(source.cards, b.Tag) {
			return fmt.Errorf("builtin does not declare %s", binding)
		}
		return nil
	}
	switch b.Kind {
	case bindingKindCard:
		if containsString(source.cards, b.Tag) {
			return nil
		}
		return fmt.Errorf("app %q cannot declare %s: card tag %q is not in its cards[]", source.app, binding, b.Tag)
	case bindingKindTool:
		// 内置工具名（tool:Bash）解析成 Server == ""，经同一条规则被拒：
		// 不在 mcp[] 里的名字（包括空的那个）一律不许。
		if containsString(source.mcps, b.Server) {
			return nil
		}
		return fmt.Errorf("app %q cannot declare %s: server %q is not in its mcp[]", source.app, binding, b.Server)
	}
	return fmt.Errorf("binding %q is invalid", binding)
}

// containsString 报告 list 里有没有 s。
func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}
