package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 配置类工具：全局 MCP 服务定义 + 每个智能体的 MCP 启用策略。
//
// 这里刻意只暴露四个具体工具（列/改全局列表、看/改单个智能体的策略），
// 不提供 get_config / update_config 这类通用配置读写。原因见 internal/api/render.go
// 里 CommandMCP 的注释：PATCH /api/config 同时能改密码、TLS 证书、端口、TTS 与
// 模型密钥……一个通用「改配置」工具等于把这些钥匙一起交给模型。
// 后续任何人想「顺手」把它扩成通用工具，请先回去读那段注释。

func init() {
	register(toolsConfig)
	register(toolsAgentMCPPolicy)
}

// ── 全局 MCP 服务定义 ─────────────────────────────────────────────

// mcpServerDef 是一个全局 MCP 服务定义，字段与主进程 GET/PATCH /api/config 的
// mcp.servers 元素一一对应（见 internal/handler/settings.go 的 configMCPServer）。
//
// Env / Headers 里通常放密钥（API key、token）。列表工具返回给模型前会打码；
// 写入时，模型可以把脱敏占位原样传回，表示「这一项沿用旧值」。
type mcpServerDef struct {
	Name      string            `json:"name" jsonschema:"全球唯一的服务名，只能包含字母、数字、_ 和 -"`
	Transport string            `json:"transport" jsonschema:"传输方式：stdio / http / sse"`
	Command   string            `json:"command,omitempty" jsonschema:"stdio 方式必填，可执行文件路径或命令名"`
	Args      []string          `json:"args,omitempty" jsonschema:"stdio 方式的命令行参数"`
	Env       map[string]string `json:"env,omitempty" jsonschema:"stdio 环境变量；密钥值会被打码，原样写回表示沿用旧值"`
	URL       string            `json:"url,omitempty" jsonschema:"http / sse 方式必填，服务地址"`
	Headers   map[string]string `json:"headers,omitempty" jsonschema:"http/sse 请求头；密钥值会被打码，原样写回表示沿用旧值"`
}

// listMCPServersResult 是 list_mcp_servers 的返回值。
type listMCPServersResult struct {
	Servers []mcpServerDef `json:"servers" jsonschema:"全局 MCP 服务列表；密钥值已打码"`
	Count   int            `json:"count" jsonschema:"服务数量"`
}

// updateMCPServersArgs 是 update_mcp_servers 的参数。
type updateMCPServersArgs struct {
	Servers []mcpServerDef `json:"servers" jsonschema:"新的完整列表，整体替换；未包含的条目会被删除"`
}

// updateMCPServersResult 是 update_mcp_servers 的返回值。
//
// 带上 Added / Removed / Changed，让模型能向用户说清「新增了 A、B，删除了 C」——
// 确认弹窗只笼统写「各项服务配置」，具体差量只有这里有。
type updateMCPServersResult struct {
	Servers []mcpServerDef `json:"servers" jsonschema:"保存后的全局 MCP 服务列表；密钥值已打码"`
	Count   int            `json:"count" jsonschema:"服务数量"`
	Added   []string       `json:"added" jsonschema:"本次新增的服务名"`
	Removed []string       `json:"removed" jsonschema:"本次删除的服务名（未包含在新列表里的旧条目）"`
	Changed []string       `json:"changed" jsonschema:"本次改动过的既有服务名（新增的不算）"`
}

// maskPlaceholder 是密钥字段打码后的占位。固定值而不是随机串：模型把它原样
// 传回时才能识别为「沿用旧值」。真实密钥里不会出现这个名字，主进程也不会拒绝它
// （MCP 的 env / headers 值不做格式校验）。
const maskPlaceholder = "<redacted>"

// tailForHint 是打码后保留的尾部字符数，只够让人分辨「是不是同一个」，不构成
// 对密钥的还原材料。
const tailForHint = 4

// mcpConfigResponse 只取 GET /api/config 里我们关心的那一段。
// 其余字段（密码状态、TLS、端口、TTS、模型密钥……）一律不解析，免得它们
// 在工具层被无意转发给模型。
type mcpConfigResponse struct {
	MCP struct {
		Servers []mcpServerDef `json:"servers"`
	} `json:"mcp"`
}

func toolsConfig(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "list_mcp_servers",
		Description: "List the global MCP server definitions (name, transport, command/url). Secret values are " +
			"masked as <redacted>; the real key is never returned.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		defs, err := fetchMCPServers(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(listMCPServersResult{Servers: maskMCPServers(defs), Count: len(defs)})
		return res, nil, err
	})
	addTool(srv, &mcp.Tool{
		Name: "update_mcp_servers",
		Description: "Replace the global MCP server list (servers not included are deleted). Call list_mcp_servers " +
			"first and pass the whole list back; keep a secret by passing its masked value or omitting env/headers. " +
			"'Add for agent X only' also needs update_agent_mcp_policy." +
			"Destructive: requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateMCPServersArgs) (*mcp.CallToolResult, any, error) {
		old, err := fetchMCPServers(ctx, gw)
		if err != nil {
			return nil, nil, fmt.Errorf("读取当前 MCP 服务列表失败，配置未变更: %w", err)
		}
		defs, err := replaceMCPServers(ctx, gw, args.Servers)
		if err != nil {
			return nil, nil, err
		}
		added, removed, changed := diffServers(old, defs)
		res, err := textResult(updateMCPServersResult{
			Servers: maskMCPServers(defs), Count: len(defs),
			Added: added, Removed: removed, Changed: changed,
		})
		return res, nil, err
	})
}

// fetchMCPServers 读 GET /api/config，只取 mcp.servers。
func fetchMCPServers(ctx context.Context, gw *Gateway) ([]mcpServerDef, error) {
	var cfg mcpConfigResponse
	if err := gw.Get(ctx, "/api/config", &cfg); err != nil {
		return nil, err
	}
	return cfg.MCP.Servers, nil
}

// replaceMCPServers 改写全局 MCP 服务列表。
//
// 只发 mcp 段：`{"mcp": {"servers": [...]}}`，其余字段一个都不传。
// PATCH /api/config 是**按键合并**（MergePatchIntoRaw），请求体里没有的键保持原值。
//
// 为什么不能「先 GET 整份配置再整份写回」：GET /api/config 返回的是**视图对象**，
// 里面有 version / has_password / tls.active / fonts.dir 这类派生只读字段，它们不在
// PATCH 白名单里，validatePatchFields 遇到任何一个就会整体 400 forbidden_field。
// 也就是说整份回写在生产上必然失败。只发 mcp 段既不会 400，也不需要知道别的配置长什么样。
//
// 同样请注意：PATCH /api/config 还能改密码、TLS、端口、TTS 与模型密钥。本函数只允许
// 出现 mcp 这一个键，**不要**给它加一个「其余字段」参数，也不要改名成 update_config。
func replaceMCPServers(ctx context.Context, gw *Gateway, want []mcpServerDef) ([]mcpServerDef, error) {
	// 还原打码密钥需要旧列表（旧 env / headers 明文）。GET 只读，不触发确认。
	oldServers, err := fetchMCPServers(ctx, gw)
	if err != nil {
		return nil, fmt.Errorf("读取当前 MCP 服务列表失败，配置未变更: %w", err)
	}
	merged := restoreMaskedSecrets(want, oldServers)

	body := map[string]any{
		"mcp": map[string]any{"servers": merged},
	}
	if err := gw.Patch(ctx, "/api/config", body, nil); err != nil {
		// PATCH 是原子的（要么整份写入要么没写），但模型看到裸的 HTTP 400 会以为
		// 改了一半并去重试，所以明说「配置未变更」。
		return nil, fmt.Errorf("写入 MCP 服务列表失败，配置未变更: %w", err)
	}
	return merged, nil
}

// diffServers 算出「新增 / 删除 / 改动」三组服务名，供模型转述给用户。
// 改动判定：同名条目的内容（transport / command / args / env / url / headers）不同。
func diffServers(old, now []mcpServerDef) (added, removed, changed []string) {
	oldByName := make(map[string]mcpServerDef, len(old))
	for _, o := range old {
		oldByName[o.Name] = o
	}
	seen := make(map[string]bool, len(now))
	for _, n := range now {
		seen[n.Name] = true
		prev, ok := oldByName[n.Name]
		switch {
		case !ok:
			added = append(added, n.Name)
		case !sameServerDef(prev, n):
			changed = append(changed, n.Name)
		}
	}
	for _, o := range old {
		if !seen[o.Name] {
			removed = append(removed, o.Name)
		}
	}
	return added, removed, changed
}

// sameServerDef 比较两个服务定义是否等价（含 args 顺序、env / headers 内容）。
func sameServerDef(a, b mcpServerDef) bool {
	return a.Name == b.Name &&
		a.Transport == b.Transport &&
		a.Command == b.Command &&
		a.URL == b.URL &&
		strings.Join(a.Args, "\x00") == strings.Join(b.Args, "\x00") &&
		sameStringMap(a.Env, b.Env) &&
		sameStringMap(a.Headers, b.Headers)
}

func sameStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// restoreMaskedSecrets 把模型传回的脱敏占位还原成旧条目里的真实值。
//
// 识别规则（以 Env 为例，Headers 同理）：
//   - 值等于 maskPlaceholder 或带旧值尾巴的「打码 + 尾巴」形态 → 用同名旧值替换；
//   - 模型整段省略 env/headers → 沿用旧条目的整段（只改 transport / command 这类
//     非密钥字段时不必重述密钥）；
//   - 别的值一律视为用户真想要的新值，原样保留。
func restoreMaskedSecrets(want, old []mcpServerDef) []mcpServerDef {
	oldByName := make(map[string]mcpServerDef, len(old))
	for _, o := range old {
		oldByName[o.Name] = o
	}

	out := make([]mcpServerDef, 0, len(want))
	for _, w := range want {
		prev, hadPrev := oldByName[w.Name]
		if hadPrev {
			w.Env = mergeSecretMap(w.Env, prev.Env)
			w.Headers = mergeSecretMap(w.Headers, prev.Headers)
		}
		out = append(out, w)
	}
	return out
}

// mergeSecretMap 合并一段密钥映射：nil（未提供）整段沿用旧值；每个打码值
// 换成同名的旧真实值。
func mergeSecretMap(incoming, prev map[string]string) map[string]string {
	if incoming == nil {
		return prev
	}
	if len(incoming) == 0 {
		// 显式传了空对象 = 清空这一段的密钥，尊重调用方。
		return incoming
	}
	out := make(map[string]string, len(incoming))
	for k, v := range incoming {
		if isMasked(v) {
			if prevVal, ok := prev[k]; ok {
				out[k] = prevVal
				continue
			}
		}
		out[k] = v
	}
	return out
}

// ── 单个智能体的 MCP 策略 ─────────────────────────────────────────

// mcpPolicy 与 model.MCPServerPolicy 一致：一张勾选清单。
//
// 一个服务勾没勾 = 在 picked 里 / 在 unpicked 里 / 两边都没写时按默认表（ClawBench
// 内置、应用自带、用户自己配的默认勾上）。所以模型改清单时必须把没动过的那些
// 名字原样保留在两份名单里，否则用户取消掉的服务会被顺手又勾上。
type mcpPolicy struct {
	Picked   []string `json:"picked,omitempty" jsonschema:"显式勾上的服务名；名字须在全局列表里存在"`
	Unpicked []string `json:"unpicked,omitempty" jsonschema:"显式取消的服务名"`

	// 旧格式字段：只在读到老数据时用于换算（与主进程 ServerPicked 同一套规则），
	// 写回时一律不带（见 toChecklist）。
	Mode            string   `json:"mode,omitempty"`
	Names           []string `json:"names,omitempty"`
	BuiltinDisabled bool     `json:"builtinDisabled,omitempty"`
}

// hasLegacyFields reports whether this row predates the checklist shape.
func (p mcpPolicy) hasLegacyFields() bool {
	return p.Mode != "" || len(p.Names) > 0 || p.BuiltinDisabled
}

// toChecklist expands the legacy mode fields into explicit picked / unpicked
// entries, using the same rule as the main process (model.ServerPicked).
//
// known 是这个智能体此刻可能拿到的服务名（全局列表 + 它所属应用带来的 +
// 内置 clawbench）：换算需要知道「当时有哪些服务」才能把 mode=selected /
// mode=none 展开成名单。
func (p mcpPolicy) toChecklist(known []string) mcpPolicy {
	if !p.hasLegacyFields() {
		return normalizePolicy(p)
	}
	picked, unpicked := make([]string, 0, len(known)), make([]string, 0, len(known))
	names := append([]string{}, known...)
	names = append(names, p.Names...)
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if legacyPicked(p, n) {
			picked = append(picked, n)
		} else {
			unpicked = append(unpicked, n)
		}
	}
	return mcpPolicy{Picked: picked, Unpicked: unpicked}
}

// legacyPicked is the old ServerPicked rule: all = on (built-in per
// builtinDisabled), none = off, selected = only the names listed.
func legacyPicked(p mcpPolicy, name string) bool {
	mode := p.Mode
	if mode != "none" && mode != "selected" {
		mode = "all"
	}
	switch mode {
	case "none":
		return false
	case "selected":
		if name == BuiltinServerName {
			return !p.BuiltinDisabled
		}
		for _, n := range p.Names {
			if n == name {
				return true
			}
		}
		return false
	default:
		if name == BuiltinServerName && p.BuiltinDisabled {
			return false
		}
		return true
	}
}

// getAgentMCPPolicyArgs 是 get_agent_mcp_policy 的参数。
type getAgentMCPPolicyArgs struct {
	AgentID string `json:"agent_id" jsonschema:"智能体 id（不是名字）"`
}

// agentMCPPolicyResult 是 get / update_agent_mcp_policy 的返回值。
type agentMCPPolicyResult struct {
	AgentID   string    `json:"agent_id" jsonschema:"智能体 id"`
	AgentName string    `json:"agent_name" jsonschema:"智能体名称"`
	Policy    mcpPolicy `json:"policy" jsonschema:"当前的 MCP 勾选清单：picked（显式勾上）/ unpicked（显式取消）"`
	// AllowedServers 按当前清单与全局列表算出该智能体实际能用的服务名，
	// 比让模型自己套默认表更不容易出错。
	AllowedServers []string `json:"allowed_servers" jsonschema:"按当前清单该智能体实际可用的服务名（含内置 clawbench）"`
	// BackendMCPSupport 提示该后端是否支持 MCP（进程内智能体不接 MCP）。
	BackendMCPSupport string `json:"backend_mcp_support" jsonschema:"supported 或 unsupported；unsupported 时改策略不产生效果"`
}

// updateAgentMCPPolicyArgs 是 update_agent_mcp_policy 的参数。
type updateAgentMCPPolicyArgs struct {
	AgentID string     `json:"agent_id" jsonschema:"智能体 id（不是名字）"`
	Policy  *mcpPolicy `json:"policy" jsonschema:"新的 MCP 勾选清单：picked（显式勾上）/ unpicked（显式取消）"`
}

func toolsAgentMCPPolicy(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "get_agent_mcp_policy",
		Description: "Show which MCP servers an agent may use: its checklist (picked / unpicked) plus the " +
			"resolved list of servers it actually gets (global, app-provided and the built-in clawbench).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getAgentMCPPolicyArgs) (*mcp.CallToolResult, any, error) {
		agent, err := fetchAgentByID(ctx, gw, args.AgentID)
		if err != nil {
			return nil, nil, err
		}
		all, err := fetchMCPServers(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(buildAgentMCPPolicyResult(agent, serverNames(all), appServerNamesForAgent(ctx, gw, agent.SourceApp)))
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "update_agent_mcp_policy",
		Description: "Change which MCP servers an agent may use: pass the full checklist (picked = explicitly on, " +
			"unpicked = explicitly off; a server in neither follows the default: ClawBench built-in, app-provided and " +
			"user-configured servers are on, scanned ones are off). Read get_agent_mcp_policy first and pass the " +
			"unchanged names back in the same list they were in. Takes effect next turn; builtin agents do not support MCP." +
			"Requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateAgentMCPPolicyArgs) (*mcp.CallToolResult, any, error) {
		if args.Policy == nil {
			return nil, nil, fmt.Errorf("缺少 policy：需要 {picked: [...], unpicked: [...]}")
		}
		// 旧形状（mode / names / builtinDisabled）已删除：模型若照老习惯传，会
		// 被静默当成「什么都没写 = 全勾」，方向反了（用户刚取消的会被重新打开）。
		if args.Policy.hasLegacyFields() {
			return nil, nil, fmt.Errorf("policy 只用 picked / unpicked 两份名单（mode / names / builtinDisabled 已删除）；先 get_agent_mcp_policy 读当前清单再改")
		}
		normalized := normalizePolicy(*args.Policy)

		// 先核对智能体存在，否则主进程的 404 文本对模型不够直观。
		if _, err := fetchAgentByID(ctx, gw, args.AgentID); err != nil {
			return nil, nil, err
		}
		all, err := fetchMCPServers(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		names := serverNames(all)
		known := make(map[string]bool, len(names))
		for _, n := range names {
			known[n] = true
		}
		known[BuiltinServerName] = true
		// 应用带来的服务不在全局列表里，但模型照着 get_agent_mcp_policy 读到的
		// 清单原样传回时必须放行——否则「把没动过的名字原样传回」这条要求做不到。
		for _, n := range appProvidedServerNames(ctx, gw) {
			known[n] = true
		}
		for _, n := range normalized.Picked {
			if !known[n] {
				return nil, nil, fmt.Errorf("服务 %q 不在全局列表里（现有：%s），请先 update_mcp_servers 添加，或改选已有服务", n, strings.Join(names, ", "))
			}
		}
		for _, n := range normalized.Unpicked {
			if !known[n] {
				return nil, nil, fmt.Errorf("服务 %q 不在全局列表里（现有：%s）", n, strings.Join(names, ", "))
			}
		}

		body := map[string]any{
			"id":          args.AgentID,
			"mcp_servers": normalized,
		}
		var resp agentRecord
		// 修改智能体的唯一端点是 PATCH /api/agents，id 在 body 里
		// （/api/agents/{id} 只有子路由，没有自身的 PATCH）。
		if patchErr := gw.Patch(ctx, "/api/agents", body, &resp); patchErr != nil {
			return nil, nil, patchErr
		}
		res, err := textResult(buildAgentMCPPolicyResult(resp, names, appServerNamesForAgent(ctx, gw, resp.SourceApp)))
		return res, nil, err
	})
}

// appProvidedServerNames 取已安装应用声明的 MCP 服务名（GET /api/apps 的摘要）。
//
// 读失败返回空：名字白名单少了它们只会让「原样传回」被拒，不至于把工具弄坏；
// 但为了不误拒，这里按应用摘要里的 mcp[] 收集。
func appProvidedServerNames(ctx context.Context, gw *Gateway) []string {
	var resp struct {
		Apps []struct {
			MCP []struct {
				Name string `json:"name"`
			} `json:"mcp"`
		} `json:"apps"`
	}
	if err := gw.Get(ctx, "/api/apps", &resp); err != nil {
		return nil
	}
	var out []string
	for _, a := range resp.Apps {
		for _, m := range a.MCP {
			if m.Name != "" {
				out = append(out, m.Name)
			}
		}
	}
	return out
}

// appServerNamesForAgent 取一个智能体能拿到的应用自带 MCP 服务名。
//
// 归属规则与主进程一致（appagents 的 appAgentServers）：
//   - 应用自带的智能体只拿自己应用的服务；
//   - 声明了 agents 的应用，它的服务不给普通智能体；
//   - 没声明 agents 的老应用，服务对所有智能体可用。
//
// sourceApp 为空表示普通智能体。
func appServerNamesForAgent(ctx context.Context, gw *Gateway, sourceApp string) []string {
	var resp struct {
		Apps []struct {
			ID  string `json:"id"`
			MCP []struct {
				Name string `json:"name"`
			} `json:"mcp"`
			Agents []struct {
				ID string `json:"id"`
			} `json:"agents"`
		} `json:"apps"`
	}
	if err := gw.Get(ctx, "/api/apps", &resp); err != nil {
		return nil
	}
	var out []string
	for _, a := range resp.Apps {
		if sourceApp != "" {
			if a.ID != sourceApp {
				continue
			}
		} else if len(a.Agents) > 0 {
			continue
		}
		for _, m := range a.MCP {
			if m.Name != "" {
				out = append(out, m.Name)
			}
		}
	}
	return out
}

// serverNames 取全局服务名（保持列表顺序）。
func serverNames(defs []mcpServerDef) []string {
	names := make([]string, 0, len(defs))
	for _, s := range defs {
		names = append(names, s.Name)
	}
	return names
}

// normalizePolicy 去重 + 去空白，顺序按调用方给的顺序。
//
// 同一个名字同时出现在两份名单里时按「勾上」算（与主进程 ServerPicked 的判定
// 顺序一致：先看 picked）。
func normalizePolicy(p mcpPolicy) mcpPolicy {
	picked := cleanNameList(p.Picked)
	inPicked := make(map[string]bool, len(picked))
	for _, n := range picked {
		inPicked[n] = true
	}
	off := make([]string, 0, len(p.Unpicked))
	for _, n := range cleanNameList(p.Unpicked) {
		if !inPicked[n] {
			off = append(off, n)
		}
	}
	return mcpPolicy{Picked: picked, Unpicked: off}
}

// cleanNameList trims, drops empties and dedupes, preserving order.
func cleanNameList(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, n := range in {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// buildAgentMCPPolicyResult 组装返回值，顺带把清单展开成实际可用的服务名。
//
// appNames 是该智能体能拿到的应用自带服务名（只算它自己的应用或没声明
// agents 的老应用，与主进程的归属规则一致）。它们跟全局服务一样是「主动加
// 的」，默认勾上，只有出现在 unpicked 里才排除。
func buildAgentMCPPolicyResult(agent agentRecord, globalNames, appNames []string) agentMCPPolicyResult {
	// agent.MCPServers 是主进程的原样 JSON：老格式（mode / names /
	// builtinDisabled）要先按同一套规则换算成清单，否则老行的 allowed_servers
	// 会与主进程实际给的相反（mode=none 的老智能体这里会报「全都可用」）。
	known := append([]string{}, globalNames...)
	known = append(known, appNames...)
	known = append(known, BuiltinServerName)
	policy := agent.MCPServers.toChecklist(known)
	support := "supported"
	// 进程内智能体（backend=builtin）没有 mcpServers 参数，策略对它不生效。
	if agent.Backend == "builtin" {
		support = "unsupported"
	}
	allowed := resolveAllowedServers(policy, globalNames)
	allowed = append(allowed, resolveAllowedServers(policy, appNames)...)
	// 内置服务：按勾选状态（没被取消就在可用列表里）。
	if support == "supported" && !containsName(policy.Unpicked, BuiltinServerName) {
		allowed = append(allowed, BuiltinServerName)
	}
	return agentMCPPolicyResult{
		AgentID:           agent.ID,
		AgentName:         agent.Name,
		Policy:            policy,
		AllowedServers:    allowed,
		BackendMCPSupport: support,
	}
}

// resolveAllowedServers 按清单过滤全局服务名（保持全局列表顺序）。
//
// 全局列表里的都是用户自己配的服务（「主动加的」），所以默认勾上：只有出现在
// unpicked 里的才排除。
func resolveAllowedServers(policy mcpPolicy, globalNames []string) []string {
	off := make(map[string]bool, len(policy.Unpicked))
	for _, n := range policy.Unpicked {
		off[n] = true
	}
	out := make([]string, 0, len(globalNames))
	for _, n := range globalNames {
		if off[n] {
			continue
		}
		out = append(out, n)
	}
	return out
}

// containsName reports whether list contains name.
func containsName(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

// ── 打码 ──────────────────────────────────────────────────────────

// maskMCPServers 返回打码后的副本；不改动入参。
func maskMCPServers(in []mcpServerDef) []mcpServerDef {
	if in == nil {
		return []mcpServerDef{}
	}
	out := make([]mcpServerDef, 0, len(in))
	for _, s := range in {
		s.Env = maskMap(s.Env)
		s.Headers = maskMap(s.Headers)
		out = append(out, s)
	}
	return out
}

// maskMap 把每个非空值换成「打码 + 尾 4 位」。空值保持空（表示没配置），
// 让模型能区分「没配」和「配了但不告诉你」。
func maskMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return m
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = maskValue(v)
	}
	return out
}

func maskValue(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= tailForHint {
		return maskPlaceholder
	}
	return maskPlaceholder + "…" + v[len(v)-tailForHint:]
}

// isMasked 判断一个值是不是本工具产出的脱敏值。
func isMasked(v string) bool {
	return v == maskPlaceholder || strings.HasPrefix(v, maskPlaceholder+"…")
}
