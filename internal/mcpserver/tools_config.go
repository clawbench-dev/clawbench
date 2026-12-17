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

// MCP 启用策略的三种取值（与主进程 MCPServerPolicy.Mode 同口径）。
const (
	mcpModeAll      = "all"
	mcpModeNone     = "none"
	mcpModeSelected = "selected"
)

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

// mcpPolicy 与 model.MCPServerPolicy 一致。mode 省略时主进程按 all 处理，
// 这里显式回报归一化后的值，免得模型以为「空 mode = 关闭」。
//
// BuiltinDisabled 是「用户把这个智能体的内置 clawbench 服务取消了」的标记。
// 内置服务默认给每个智能体都挂上，只有它是 true 才不挂；主进程 PATCH 时按
// 原值写回，所以模型改策略时必须把读到的这个值原样传回来，否则会顺手把
// 用户取消掉的又打开。
type mcpPolicy struct {
	Mode            string   `json:"mode" jsonschema:"all = 全部全局服务，none = 关闭 MCP，selected = 只用 names 里的服务"`
	Names           []string `json:"names,omitempty" jsonschema:"仅 mode=selected 时有效，名字须在全局列表里存在"`
	BuiltinDisabled bool     `json:"builtinDisabled,omitempty" jsonschema:"是否取消了内置 clawbench 服务（默认不取消，即内置服务默认开启）"`
}

// getAgentMCPPolicyArgs 是 get_agent_mcp_policy 的参数。
type getAgentMCPPolicyArgs struct {
	AgentID string `json:"agent_id" jsonschema:"智能体 id（不是名字）"`
}

// agentMCPPolicyResult 是 get / update_agent_mcp_policy 的返回值。
type agentMCPPolicyResult struct {
	AgentID   string    `json:"agent_id" jsonschema:"智能体 id"`
	AgentName string    `json:"agent_name" jsonschema:"智能体名称"`
	Policy    mcpPolicy `json:"policy" jsonschema:"当前的 MCP 启用策略"`
	// AllowedServers 按当前策略与全局列表算出该智能体实际能用的服务名，
	// 比让模型自己套 all/selected 规则更不容易出错。
	AllowedServers []string `json:"allowed_servers" jsonschema:"按当前策略该智能体实际可用的全局服务名；all 模式下是全部"`
	// BackendMCPSupport 提示该后端是否支持 MCP（进程内智能体不接 MCP）。
	BackendMCPSupport string `json:"backend_mcp_support" jsonschema:"supported 或 unsupported；unsupported 时改策略不产生效果"`
}

// updateAgentMCPPolicyArgs 是 update_agent_mcp_policy 的参数。
type updateAgentMCPPolicyArgs struct {
	AgentID string     `json:"agent_id" jsonschema:"智能体 id（不是名字）"`
	Policy  *mcpPolicy `json:"policy" jsonschema:"新的 MCP 启用策略；mode 取 all、none 或 selected"`
}

func toolsAgentMCPPolicy(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name:        "get_agent_mcp_policy",
		Description: "Show which global MCP servers an agent may use (mode all/none/selected + resolved names).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args getAgentMCPPolicyArgs) (*mcp.CallToolResult, any, error) {
		agent, err := fetchAgentByID(ctx, gw, args.AgentID)
		if err != nil {
			return nil, nil, err
		}
		all, err := fetchMCPServers(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(buildAgentMCPPolicyResult(agent, serverNames(all)))
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "update_agent_mcp_policy",
		Description: "Change which global MCP servers an agent may use (per-agent policy only). Takes effect next turn; " +
			"builtin agents do not support MCP." +
			"Requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateAgentMCPPolicyArgs) (*mcp.CallToolResult, any, error) {
		if args.Policy == nil {
			return nil, nil, fmt.Errorf("缺少 policy：需要 {mode: all|none|selected, names: [...]}")
		}
		normalized, err := normalizePolicy(*args.Policy)
		if err != nil {
			return nil, nil, err
		}

		// 先核对智能体存在，否则主进程的 404 文本对模型不够直观。
		if _, err = fetchAgentByID(ctx, gw, args.AgentID); err != nil {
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
		if normalized.Mode == mcpModeSelected {
			if len(normalized.Names) == 0 {
				return nil, nil, fmt.Errorf("mode=selected 时 names 不能为空；要关闭 MCP 请用 mode=none")
			}
			for _, n := range normalized.Names {
				if !known[n] {
					return nil, nil, fmt.Errorf("服务 %q 不在全局列表里（现有：%s），请先 update_mcp_servers 添加，或改选已有服务", n, strings.Join(names, ", "))
				}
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
		res, err := textResult(buildAgentMCPPolicyResult(resp, names))
		return res, nil, err
	})
}

// serverNames 取全局服务名（保持列表顺序）。
func serverNames(defs []mcpServerDef) []string {
	names := make([]string, 0, len(defs))
	for _, s := range defs {
		names = append(names, s.Name)
	}
	return names
}

// normalizePolicy 校验并归一化策略。
func normalizePolicy(p mcpPolicy) (mcpPolicy, error) {
	switch p.Mode {
	case "", mcpModeAll:
		return mcpPolicy{Mode: mcpModeAll, BuiltinDisabled: p.BuiltinDisabled}, nil
	case mcpModeNone:
		return mcpPolicy{Mode: mcpModeNone, BuiltinDisabled: p.BuiltinDisabled}, nil
	case mcpModeSelected:
		// 去重 + 去空白，顺序按调用方给的顺序。
		seen := make(map[string]bool, len(p.Names))
		names := make([]string, 0, len(p.Names))
		for _, n := range p.Names {
			n = strings.TrimSpace(n)
			if n == "" || seen[n] {
				continue
			}
			seen[n] = true
			names = append(names, n)
		}
		return mcpPolicy{Mode: mcpModeSelected, Names: names, BuiltinDisabled: p.BuiltinDisabled}, nil
	default:
		return mcpPolicy{}, fmt.Errorf("policy.mode 必须是 all、none 或 selected，收到 %q", p.Mode)
	}
}

// buildAgentMCPPolicyResult 组装返回值，顺带把策略展开成实际可用服务名。
func buildAgentMCPPolicyResult(agent agentRecord, globalNames []string) agentMCPPolicyResult {
	policy := normalizeOrAll(agent.MCPServers)
	support := "supported"
	// 进程内智能体（backend=builtin）没有 mcpServers 参数，策略对它不生效。
	if agent.Backend == "builtin" {
		support = "unsupported"
	}
	allowed := resolveAllowedServers(policy, globalNames)
	// 内置服务默认开启（应用智能体除外，mode=none 时整体关闭），把它也算进
	// 「实际可用」，否则模型会告诉用户「你没有可用服务」而实际上内置工具是挂着的。
	if support == "supported" && policy.Mode != mcpModeNone && agent.SourceApp == "" && !policy.BuiltinDisabled {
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

// normalizeOrAll 把读到的不合法 / 空 mode 归一为 all，与主进程
// MCPServerPolicy.Normalized 同口径（零值不能等于 none）。
func normalizeOrAll(p mcpPolicy) mcpPolicy {
	switch p.Mode {
	case mcpModeNone:
		return mcpPolicy{Mode: mcpModeNone, BuiltinDisabled: p.BuiltinDisabled}
	case mcpModeSelected:
		return mcpPolicy{Mode: mcpModeSelected, Names: p.Names, BuiltinDisabled: p.BuiltinDisabled}
	default:
		return mcpPolicy{Mode: mcpModeAll, BuiltinDisabled: p.BuiltinDisabled}
	}
}

// resolveAllowedServers 按策略过滤全局服务名（保持全局列表顺序）。
func resolveAllowedServers(policy mcpPolicy, globalNames []string) []string {
	switch policy.Mode {
	case mcpModeNone:
		return []string{}
	case mcpModeSelected:
		selected := make(map[string]bool, len(policy.Names))
		for _, n := range policy.Names {
			selected[n] = true
		}
		out := make([]string, 0, len(policy.Names))
		for _, n := range globalNames {
			if selected[n] {
				out = append(out, n)
			}
		}
		return out
	default:
		return append([]string{}, globalNames...)
	}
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
