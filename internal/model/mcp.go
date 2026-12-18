package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// MCPConfig is the global list of MCP servers available to ACP agents.
//
// The definition lives here (one copy, keys included); each agent only stores a
// POLICY saying which of these it may use. Splitting definition from policy is
// what keeps API keys in one place: editing a key once updates every agent,
// instead of asking the user to paste it into ten agent records.
//
// Scope: ACP transport only. The in-process backend has no `mcpServers`
// parameter, so a
// CLI session reads its own config file and this list has no effect there.
type MCPConfig struct {
	Servers []MCPServer `yaml:"servers"`
}

// MCPServer is one MCP server definition.
//
// Transport selects which of the other fields are meaningful:
//
//	stdio  command, args, env
//	http   url, headers
//	sse    url, headers
type MCPServer struct {
	// Name identifies the server. It is sent to the agent as the ACP server
	// name, so it must be stable: several agents key their MCP schema cache by
	// it, and changing it makes them re-discover the tools.
	Name string `yaml:"name"`
	// Transport is "stdio", "http" or "sse".
	Transport string `yaml:"transport"`
	// Command is the executable for stdio. Required for stdio.
	Command string `yaml:"command,omitempty"`
	// Args are the command's arguments.
	Args []string `yaml:"args,omitempty"`
	// Env is the environment for a stdio server. Values are secrets and are
	// returned to the client in plaintext (the settings page behaves like the
	// STT / RAG / TTS api_key fields).
	Env map[string]string `yaml:"env,omitempty"`
	// URL is the endpoint for http / sse.
	URL string `yaml:"url,omitempty"`
	// Headers are request headers for http / sse (typically auth tokens).
	Headers map[string]string `yaml:"headers,omitempty"`

	// AppID / AppScoped are internal routing metadata for a server that came
	// from an installed app. They are never sent to an agent (ACP has no such
	// fields) and never persisted in config.yaml.
	//
	// AppScoped marks an app that declares its own agents: its MCP servers are
	// only for those agents. A legacy app (no agents) keeps the old "available
	// to every agent" behavior.
	AppID     string `yaml:"-" json:"-"`
	AppScoped bool   `yaml:"-" json:"-"`
}

// MCP transport names.
const (
	MCPTransportStdio = "stdio"
	MCPTransportHTTP  = "http"
	MCPTransportSSE   = "sse"
)

// BuiltinMCPServerName 是 ClawBench 内置 MCP 服务的虚拟名字。
//
// 它是一条「虚拟服务」：不出现在用户配置的 mcp.servers 里（不落库），但
// 智能体的策略 names 可以包含它——用户在可选服务列表里勾选它就等于启用。
// ResolveMCPServers 遇到它时动态生成 stdio 配置（指向本进程的 --mcp-server）。
const BuiltinMCPServerName = "clawbench"

// builtinServerProvider 由 mcpserver 包在 init() 里注册，返回内置服务的
// 具体配置（可执行文件路径等）。默认返回 false——model 不能 import
// mcpserver（会成环），所以用这个回调绕开依赖方向。
//
// 入参是智能体 id：内置服务的启动命令里要带上「我是谁」（--agent-id），
// 子进程回调主进程时才能按这个身份做权限判断。命令是平台生成的，模型改不
// 了它——这正是身份可以走启动命令、却不能走工具参数的原因。
var builtinServerProvider = func(agentID string) (MCPServer, bool) { return MCPServer{}, false }

// RegisterBuiltinServer 由 mcpserver 在 init() 里调用，提供内置服务的构造。
//
// 必须在 ResolveMCPServers 第一次被调用之前完成——init() 满足这个时序
// （包初始化先于 main）。未注册时内置服务不会出现，是安全的降级。
func RegisterBuiltinServer(fn func(agentID string) (MCPServer, bool)) {
	if fn != nil {
		builtinServerProvider = fn
	}
}

// appServerProvider 由应用托管在装配时注册，返回"已安装应用声明的 MCP 服务"。
//
// 和 builtinServerProvider 同一个理由：model 不能 import apphost（会成环），
// 所以用回调绕开依赖方向。应用目录是这些服务的唯一来源——它们不写进用户的
// 配置文件，卸载应用就一起消失。
var appServerProvider = func() []MCPServer { return nil }

// RegisterAppMCPServers 注册应用提供的 MCP 服务。
//
// 传 nil 表示关掉（应用托管未启用）。回调在每轮解析时调用，装/卸应用不需要
// 重新注册。
func RegisterAppMCPServers(fn func() []MCPServer) {
	if fn == nil {
		appServerProvider = func() []MCPServer { return nil }
		return
	}
	appServerProvider = fn
}

// MCPPolicyMode is the LEGACY per-agent MCP policy shape.
//
// 方案（docs/plans/2026-12-17-agent-capability-checklist-design.md）之后，勾选
// 状态改由 MCPServerPolicy.Picked / Unpicked 表达，三种模式不再参与判断；这里
// 保留常量只是为了让老数据的换算函数（LegacyMode）读得懂旧字段。
//
// Deprecated: 新代码不要再用 Mode。
type MCPPolicyMode string

const (
	// MCPPolicyAll enables every server in the global list.
	MCPPolicyAll MCPPolicyMode = "all"
	// MCPPolicyNone disables MCP entirely for the agent.
	MCPPolicyNone MCPPolicyMode = "none"
	// MCPPolicySelected enables only the servers named in Names.
	MCPPolicySelected MCPPolicyMode = "selected"
)

// MCPServerPolicy is an agent's MCP checklist: which servers this agent gets.
//
// 判断一个服务勾没勾（见 ServerPicked）：
//   - 在 Picked 里 → 勾上；
//   - 在 Unpicked 里 → 取消；
//   - 两边都不在 → 按默认表：ClawBench 内置服务、应用自带的服务、用户自己配的
//     全局服务默认勾上（新加的服务不用写任何智能体记录就自动勾上）；扫描发现
//     的那一类 MCP 没有，所以全部默认勾。
//
// 老数据（Mode / Names）不迁移：读取时由 LegacyMode() 换算成上述语义。
type MCPServerPolicy struct {
	// Picked / Unpicked 是用户显式勾上 / 显式取消的服务名。
	Picked   []string `json:"picked,omitempty"`
	Unpicked []string `json:"unpicked,omitempty"`

	// Mode / Names / BuiltinDisabled 是旧格式字段，只在读取老数据时用于换算，
	// 保存时一律写空（见 Normalized）。
	Mode            MCPPolicyMode `json:"mode,omitempty"`
	Names           []string      `json:"names,omitempty"`
	BuiltinDisabled bool          `json:"builtinDisabled,omitempty"`
}

// Normalized returns the policy with the legacy fields dropped: after one save
// the row carries only the checklist (Picked / Unpicked).
//
// ⚠️ 只用于「刚收到、只有新字段」的入参（PATCH 请求体、新行）。要从一条**老格式**
// 的行换算成新格式再落库，必须用 ToChecklist——否则老字段会被直接扔掉，
// mode=none 的智能体一次无关保存就变成「全勾」。
func (p MCPServerPolicy) Normalized() MCPServerPolicy {
	return MCPServerPolicy{
		Picked:   normalizeNames(p.Picked),
		Unpicked: normalizeNames(p.Unpicked),
	}
}

// hasLegacyFields reports whether this policy was written before the checklist
// shape existed (mode / names / builtinDisabled present).
func (p MCPServerPolicy) hasLegacyFields() bool {
	return p.Mode != "" || len(p.Names) > 0 || p.BuiltinDisabled
}

// ToChecklist converts a policy to the checklist shape, expanding the legacy
// mode fields into explicit Picked / Unpicked entries against the servers known
// right now (global list + app-provided + built-in).
//
// 这是「老数据不迁移、下次保存写成新格式」里的那一步换算：读的时候按
// ServerPicked 换算，写的时候必须把换算结果存下来，而不是把老字段丢掉。
// 换算是逐名字用 ServerPicked 算出来的，所以读写只有一套规则。
//
// 边界（与设计文档一致）：老行里「全部禁用」的智能体换算后会把**当前已知**的
// 服务全列进 Unpicked；以后新加的服务不在名单里，仍按默认表自动勾上。
func (p MCPServerPolicy) ToChecklist() MCPServerPolicy {
	if !p.hasLegacyFields() {
		return p.Normalized()
	}
	names := make([]string, 0, len(p.Names)+4)
	seen := make(map[string]bool)
	add := func(n string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	for _, s := range MCPServersSnapshot() {
		add(s.Name)
	}
	for _, s := range appServerProvider() {
		add(s.Name)
	}
	add(BuiltinMCPServerName)
	for _, n := range p.Names {
		add(n)
	}
	out := MCPServerPolicy{}
	for _, n := range names {
		if ServerPicked(p, n) {
			out.Picked = append(out.Picked, n)
		} else {
			out.Unpicked = append(out.Unpicked, n)
		}
	}
	sort.Strings(out.Picked)
	sort.Strings(out.Unpicked)
	return out.Normalized()
}

// LegacyMode returns the old mode field as stored, for the reader that has to
// convert a pre-checklist row. Empty means "the row predates the column" and is
// read as all (the same default the old Normalized used).
func (p MCPServerPolicy) LegacyMode() MCPPolicyMode {
	switch p.Mode {
	case MCPPolicyNone, MCPPolicySelected:
		return p.Mode
	default:
		return MCPPolicyAll
	}
}

// normalizeNames trims, drops empties and dedupes, preserving order.
func normalizeNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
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

// ServerPicked reports whether this agent's checklist has the named server on.
//
// 规则（与计划文档的默认勾选表一致）：
//  1. 显式勾上 → 勾；
//  2. 显式取消 → 不勾；
//  3. 两边都没写 → 老数据按旧模式换算（all = 勾、none = 不勾、selected = 看
//     Names 里有没有它）；新数据（没有任何旧字段）一律默认勾——ClawBench 内置
//     服务、应用自带的服务、用户配的全局服务都属于「主动加的」，新加的自动勾上。
func ServerPicked(policy MCPServerPolicy, name string) bool {
	if containsName(policy.Picked, name) {
		return true
	}
	if containsName(policy.Unpicked, name) {
		return false
	}
	// 旧格式：只有真的读到过旧字段时才按它换算。新行（三个旧字段全空）走默认勾。
	if policy.hasLegacyFields() {
		switch policy.LegacyMode() {
		case MCPPolicyNone:
			return false
		case MCPPolicySelected:
			// 内置服务在旧语义里由 BuiltinDisabled 单独控制，不看 names。
			if name == BuiltinMCPServerName {
				return !policy.BuiltinDisabled
			}
			return containsName(policy.Names, name)
		}
		// all：内置服务看 BuiltinDisabled，其余全勾。
		if name == BuiltinMCPServerName && policy.BuiltinDisabled {
			return false
		}
		return true
	}
	return true
}

func containsName(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}
	return false
}

// MCPCapabilities is the subset of an agent's advertised MCP capabilities that
// affects what we may send.
//
// stdio is mandatory in the ACP spec and therefore never advertised; http and
// sse are optional and MUST be filtered. Sending sse to a backend that does not
// support it is a hard failure, not a graceful degradation: codex-acp throws
// `RequestError.invalidRequest` and the whole session/new fails.
//
// Defined here (not in internal/ai) because internal/model must not import
// internal/ai — that would close the dependency cycle the backend registry
// already avoids with function variables.
type MCPCapabilities struct {
	HTTP bool
	SSE  bool
}

// mcpUnsupported is the set of backends whose BackendSpec declares
// MCPUnsupported. Populated by the backend registry at init; the fact itself
// lives in the backend's own Spec, not here.
//
// It stays a registry rather than reading BackendRegistry on every call because
// ResolveMCPServers runs on the prompt hot path and BackendRegistry is a slice
// that a test can reset.
var (
	mcpUnsupportedMu sync.RWMutex
	mcpUnsupported   = map[string]bool{}
)

// Two further MCP facts a backend's spec can declare, and the on-disk session
// list quirk. All three are per-backend negatives that the settings UI used to
// keep as its own lists of backend ids (AgentMCPSection.vue's NO_SSE_BACKENDS /
// SLOW_START_BACKENDS and AcpSessionDrawer.vue's `backend !== 'codex'`), which
// meant a new backend had to be remembered in a Vue file as well as here.
var (
	mcpCapMu         sync.RWMutex
	mcpRejectsSSE    = map[string]bool{}
	mcpAttachesAsync = map[string]bool{}
	emptyTitleHidden = map[string]bool{}
)

// RegisterMCPUnsupported records that backendID silently ignores the
// `mcpServers` field. Called by the backend registry for every plugin whose
// Spec sets MCPUnsupported. Idempotent: re-registering the same id is a no-op.
func RegisterMCPUnsupported(backendID string) {
	mcpUnsupportedMu.Lock()
	defer mcpUnsupportedMu.Unlock()
	mcpUnsupported[backendID] = true
}

// BackendSupportsMCP reports whether the probe found this backend honoring the
// `mcpServers` field. Unknown backends are assumed to support it: the registry
// only contains measured negatives, and new backends should be probed rather
// than silently disabled.
func BackendSupportsMCP(backend string) bool {
	mcpUnsupportedMu.RLock()
	defer mcpUnsupportedMu.RUnlock()
	return !mcpUnsupported[backend]
}

// RegisterMCPRejectsSSE records that backendID's adapter fails session/new when
// handed an `sse` server. Called by the backend registry for every plugin whose
// Spec sets MCPRejectsSSE.
func RegisterMCPRejectsSSE(backendID string) {
	mcpCapMu.Lock()
	defer mcpCapMu.Unlock()
	mcpRejectsSSE[backendID] = true
}

// RegisterMCPAttachesAsync records that backendID attaches injected servers
// asynchronously after session/new. Called by the backend registry for every
// plugin whose Spec sets MCPAttachesAsync.
func RegisterMCPAttachesAsync(backendID string) {
	mcpCapMu.Lock()
	defer mcpCapMu.Unlock()
	mcpAttachesAsync[backendID] = true
}

// BackendRejectsMCPTransport reports whether an MCP server of this transport
// must not be offered for the backend at all. Only `sse` can be rejected today
// (stdio is mandatory in ACP; http is only filtered by what the agent
// advertised). Unknown backends are assumed to accept it.
func BackendRejectsMCPTransport(backendID, transport string) bool {
	if transport != "sse" {
		return false
	}
	mcpCapMu.RLock()
	defer mcpCapMu.RUnlock()
	return mcpRejectsSSE[backendID]
}

// BackendMCPAttachesAsync reports whether the backend mounts injected servers
// asynchronously, i.e. whether the UI should say a new server "may take a
// moment" rather than assume the setting did nothing.
func BackendMCPAttachesAsync(backendID string) bool {
	mcpCapMu.RLock()
	defer mcpCapMu.RUnlock()
	return mcpAttachesAsync[backendID]
}

// ResolveMCPServers returns the servers to inject for one agent, already
// filtered by policy, backend support and the agent's advertised capabilities.
//
// Package-level and snapshot-backed on purpose. It runs on the prompt hot path,
// where reading the mutable ConfigInstance would race with a concurrent PATCH
// (applyConfigPatch rewrites it in place under a lock this package cannot take).
//
// agentID (not *Agent) is equally deliberate: callers must pass the ID and let
// this function read the CURRENT agent record. ACPConn keeps a one-shot snapshot
// of the agent (newACPConn stores the pointer and never refreshes it) while
// UpdateAgent publishes a copy-on-write replacement, so reading that snapshot
// would make a policy change invisible to an existing connection forever.
//
// caps is the agent's advertised capability set. Callers that do not know it
// yet (before Initialize) must pass the zero value: only stdio is returned,
// which is always safe.
func ResolveMCPServers(agentID string, caps MCPCapabilities) []MCPServer {
	agent := GetAgent(agentID)
	if agent == nil {
		// No agent record means no policy to honor. Returning the global list
		// would apply MCP to something we cannot attribute; returning nothing
		// is the conservative choice.
		return nil
	}
	if !BackendSupportsMCP(agent.Backend) {
		return nil
	}

	policy := agent.MCPServers
	seen := make(map[string]bool)
	var out []MCPServer
	if agent.SourceApp != "" {
		out = appAgentServers(agent.SourceApp, appServerProvider(), MCPServersSnapshot(), policy, caps, seen)
	} else {
		out = userServers(MCPServersSnapshot(), appServerProvider(), policy, caps, seen)
	}
	// 内置服务是虚拟的：不在用户配置里，按勾选状态决定挂不挂。它是 stdio，
	// 永远满足传输能力门。
	if ServerPicked(policy, BuiltinMCPServerName) {
		if s, ok := builtinServerProvider(agentID); ok {
			out = append(out, s)
		}
	}
	return withAgentPlaceholder(out, agentID)
}

// AgentIDPlaceholder 是 MCP 服务参数 / 环境变量里的「智能体 id」占位符。
//
// 第三方服务是全局共享的一条定义（不是每个智能体一条），要让它们也知道
// 「我是谁」，就在参数里写 {{AGENT_ID}}，解析时替换成真实的智能体 id。
// 不写占位符 = 不带身份 = 不做智能体级限制（只按项目归属校验）——这是有意
// 的：否则用户现有的服务配完就全挂了。
//
// 与 {{APP_DIR}}（internal/handler/apps.go）同一个做法。
const AgentIDPlaceholder = "{{AGENT_ID}}"

// withAgentPlaceholder 把每条服务参数与环境变量里的 {{AGENT_ID}} 替换成
// agentID。替换发生在**解析期**，不在存储期：配置里永远存着原文。
//
// 返回新切片，不改入参（ResolveMCPServers 的结果可能被调用方缓存或比较）。
func withAgentPlaceholder(servers []MCPServer, agentID string) []MCPServer {
	if agentID == "" || len(servers) == 0 {
		return servers
	}
	out := make([]MCPServer, 0, len(servers))
	for _, s := range servers {
		cp := s
		if len(s.Args) > 0 {
			cp.Args = make([]string, len(s.Args))
			for i, a := range s.Args {
				cp.Args[i] = strings.ReplaceAll(a, AgentIDPlaceholder, agentID)
			}
		}
		if len(s.Env) > 0 {
			cp.Env = make(map[string]string, len(s.Env))
			for k, v := range s.Env {
				cp.Env[k] = strings.ReplaceAll(v, AgentIDPlaceholder, agentID)
			}
		}
		out = append(out, cp)
	}
	return out
}

// appAgentServers resolves the list for an app agent: its own app's servers
// come FIRST, so a same-named user server cannot shadow the app's built-in one.
// 勾选状态按 ServerPicked 判断，跟普通智能体同一套规则。
func appAgentServers(appID string, appServers, servers []MCPServer, policy MCPServerPolicy, caps MCPCapabilities, seen map[string]bool) []MCPServer {
	out := make([]MCPServer, 0, len(servers)+1)
	for _, s := range appServers {
		if s.AppID != appID {
			continue
		}
		if !ServerPicked(policy, s.Name) {
			continue
		}
		if !transportAllowed(s.Transport, caps) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	for _, s := range servers {
		if !ServerPicked(policy, s.Name) {
			continue
		}
		if seen[s.Name] || !transportAllowed(s.Transport, caps) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	return out
}

// userServers resolves the list for an ordinary agent: its configured servers
// first, then servers brought by legacy apps that declare no agents of their
// own. A same-named user server wins.
func userServers(servers, appServers []MCPServer, policy MCPServerPolicy, caps MCPCapabilities, seen map[string]bool) []MCPServer {
	out := make([]MCPServer, 0, len(servers)+1)
	for _, s := range servers {
		if !ServerPicked(policy, s.Name) {
			continue
		}
		if !transportAllowed(s.Transport, caps) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	for _, s := range appServers {
		// 老应用（没声明 agents）带来的服务对所有智能体可见，按勾选状态决定
		// 给不给（默认勾上，用户可取消）。
		if seen[s.Name] || s.AppScoped || !transportAllowed(s.Transport, caps) {
			continue
		}
		if !ServerPicked(policy, s.Name) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	return out
}

// transportAllowed applies the capability gate. stdio is always allowed; the
// optional transports require the agent to have advertised them.
func transportAllowed(transport string, caps MCPCapabilities) bool {
	switch transport {
	case MCPTransportStdio:
		return true
	case MCPTransportHTTP:
		return caps.HTTP
	case MCPTransportSSE:
		return caps.SSE
	default:
		// Unknown transport: drop it rather than forwarding something the
		// agent will reject. Validation rejects unknown transports at save
		// time, so this only fires for a hand-edited config.yaml.
		return false
	}
}

// MCPPolicyVersion returns a stable hash of what this agent WOULD receive,
// ignoring capabilities.
//
// Capabilities are excluded on purpose. They are only known after Initialize,
// which happens inside spawnLocked — before every injection point. Computing the
// version from the filtered list would therefore hash "stdio only" at the moment
// the connection is created, while the session actually receives the full list,
// so the next turn would always see a mismatch and reconnect once per process.
//
// The cost of excluding them: adding an sse server for an agent that cannot use
// sse triggers one needless reconnect. That is far cheaper than a reconnect on
// every fresh process.
//
// An empty list returns "": nothing configured, nothing to compare.
func MCPPolicyVersion(agentID string) string {
	agent := GetAgent(agentID)
	if agent == nil || !BackendSupportsMCP(agent.Backend) {
		return ""
	}

	selected := versionServers(agent, agent.MCPServers)
	if len(selected) == 0 {
		return ""
	}

	// Sorting is load-bearing. Env and Headers are maps, and Go randomizes map
	// iteration order, so an unsorted encoding would produce a different hash
	// on every call — turning the version check into "reconnect every turn".
	sum := sha256.Sum256([]byte(stableServersJSON(selected)))
	return hex.EncodeToString(sum[:8])
}

// versionServers builds the list whose hash is the policy version. Its filter
// rules must match ResolveMCPServers exactly (minus capabilities), otherwise the
// version would claim "unchanged" while the actual list changed.
func versionServers(agent *Agent, policy MCPServerPolicy) []MCPServer {
	servers := MCPServersSnapshot()
	selected := make([]MCPServer, 0, len(servers)+1)
	seen := make(map[string]bool, len(servers))
	for _, s := range servers {
		if !ServerPicked(policy, s.Name) {
			continue
		}
		seen[s.Name] = true
		selected = append(selected, s)
	}
	// 应用服务也要进版本号，否则装 / 卸应用、改绑定不会触发重连，工具一直不出现。
	for _, s := range appServerProvider() {
		if !includeAppServerInVersion(agent, s, policy, seen) {
			continue
		}
		seen[s.Name] = true
		selected = append(selected, s)
	}
	// 内置服务的开关状态必须进版本号，否则用户取消/恢复后版本不变、会话不重建。
	// 它的配置是稳定的（同一可执行文件路径），所以只要 provider 每次返回相同
	// 内容，版本就不会每轮抖动。
	if ServerPicked(policy, BuiltinMCPServerName) {
		if s, ok := builtinServerProvider(agent.ID); ok {
			selected = append(selected, s)
		}
	}
	return selected
}

// includeAppServerInVersion applies the app-server filter for the version hash.
func includeAppServerInVersion(agent *Agent, s MCPServer, policy MCPServerPolicy, seen map[string]bool) bool {
	if seen[s.Name] {
		return false
	}
	if agent.SourceApp != "" {
		if s.AppID != agent.SourceApp {
			return false
		}
		return ServerPicked(policy, s.Name)
	}
	// 普通智能体：声明了 agents 的应用服务不给它；老应用的服务按勾选状态决定
	// （跟 userServers 的过滤规则必须一致，否则取消之后版本号不变、会话不重连）。
	return !s.AppScoped && ServerPicked(policy, s.Name)
}

// stableServersJSON renders servers deterministically: slices in their declared
// order, map keys sorted.
func stableServersJSON(servers []MCPServer) string {
	type stableServer struct {
		Name      string            `json:"name"`
		Transport string            `json:"transport"`
		Command   string            `json:"command,omitempty"`
		Args      []string          `json:"args,omitempty"`
		Env       map[string]string `json:"env,omitempty"`
		URL       string            `json:"url,omitempty"`
		Headers   map[string]string `json:"headers,omitempty"`
	}
	// encoding/json sorts map keys, which is exactly the determinism we need.
	// AppID/AppScoped are deliberately excluded: they are routing metadata, not
	// part of what the agent receives, and a change in them must not force a
	// reconnect. The field-by-field copy is explicit so a future MCPServer field
	// cannot silently leak into (or out of) the hash.
	stable := make([]stableServer, 0, len(servers))
	for _, s := range servers {
		stable = append(stable, stableServer{
			Name:      s.Name,
			Transport: s.Transport,
			Command:   s.Command,
			Args:      s.Args,
			Env:       s.Env,
			URL:       s.URL,
			Headers:   s.Headers,
		})
	}
	b, err := json.Marshal(stable)
	if err != nil {
		// Marshal of these types cannot fail; fall back to a name-only
		// rendering rather than panicking inside a hot path.
		names := make([]string, 0, len(servers))
		for _, s := range servers {
			names = append(names, s.Name)
		}
		sort.Strings(names)
		return strings.Join(names, ",")
	}
	return string(b)
}

// mcpSnapshot holds the current MCP config for lock-free reads.
//
// ConfigInstance is documented as "set once during startup, read-only
// afterwards", but applyConfigPatch rewrites it in place under the handler's
// configMutex — a lock that internal/ai cannot take (wrong dependency
// direction). Readers on the prompt hot path would race with a concurrent
// PATCH. Publishing an immutable snapshot through an atomic pointer gives those
// readers a value that never changes underneath them.
var mcpSnapshot atomic.Pointer[MCPConfig]

// PublishMCPSnapshot installs a deep copy of cfg as the value readers see.
// Called after a config patch (and at startup).
func PublishMCPSnapshot(cfg MCPConfig) {
	clone := MCPConfig{Servers: make([]MCPServer, 0, len(cfg.Servers))}
	for _, s := range cfg.Servers {
		clone.Servers = append(clone.Servers, s.clone())
	}
	mcpSnapshot.Store(&clone)
}

// MCPServersSnapshot returns the current server list. Safe to call from any
// goroutine; the returned slice must not be mutated by the caller.
func MCPServersSnapshot() []MCPServer {
	if snap := mcpSnapshot.Load(); snap != nil {
		return snap.Servers
	}
	return nil
}

// MCPServerExists 报告一个 MCP 服务名现在还有没有对应的服务定义。
//
// 给「删掉服务后从所有智能体的清单里摘掉这个名字」的清理当存在判据用（见
// agentstore.PruneMCPServers）。三类都算存在：用户配的全局服务、应用带来的
// 服务、以及那条虚拟的内置服务——它们都是「能勾的东西」。
//
// 注意这是「存在」而不是「能勾的候选」：两者不一样，技能那边有一类「该智
// 能体原生」的技能不在候选列表里但确实存在（它自己会读），按候选判会误删。
func MCPServerExists(name string) bool {
	if name == BuiltinMCPServerName {
		return true
	}
	for _, s := range MCPServersSnapshot() {
		if s.Name == name {
			return true
		}
	}
	for _, s := range appServerProvider() {
		if s.Name == name {
			return true
		}
	}
	return false
}

// clone deep-copies the server so a later in-place edit of the source maps
// cannot leak into a published snapshot.
func (s MCPServer) clone() MCPServer {
	out := s
	if s.Args != nil {
		out.Args = append([]string(nil), s.Args...)
	}
	if s.Env != nil {
		out.Env = make(map[string]string, len(s.Env))
		for k, v := range s.Env {
			out.Env[k] = v
		}
	}
	if s.Headers != nil {
		out.Headers = make(map[string]string, len(s.Headers))
		for k, v := range s.Headers {
			out.Headers[k] = v
		}
	}
	return out
}

// ValidateMCPServers checks a candidate list and returns the first problem.
//
// Called from the settings handler before persisting. Name/transport/URL rules
// are enforced here so the API layer does not have to duplicate them.
//
// The command check (exec.LookPath) lives in the handler, not here: it is
// environment-dependent and would make this package's tests depend on which
// binaries happen to be installed.
func ValidateMCPServers(servers []MCPServer) error {
	seen := make(map[string]bool, len(servers))
	for i, s := range servers {
		if strings.TrimSpace(s.Name) == "" {
			return fmt.Errorf("mcp.servers[%d].name must not be empty", i)
		}
		if seen[s.Name] {
			return fmt.Errorf("mcp.servers[%d].name %q is duplicated", i, s.Name)
		}
		seen[s.Name] = true
		for _, r := range s.Name {
			if !isMCPNameChar(r) {
				return fmt.Errorf("mcp.servers[%d].name %q may only contain letters, digits, '_' and '-'", i, s.Name)
			}
		}

		switch s.Transport {
		case MCPTransportStdio:
			if strings.TrimSpace(s.Command) == "" {
				return fmt.Errorf("mcp.servers[%d].command is required for a stdio server", i)
			}
		case MCPTransportHTTP, MCPTransportSSE:
			if strings.TrimSpace(s.URL) == "" {
				return fmt.Errorf("mcp.servers[%d].url is required for a %s server", i, s.Transport)
			}
		default:
			return fmt.Errorf("mcp.servers[%d].transport must be one of: stdio, http, sse", i)
		}
	}
	return nil
}

func isMCPNameChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') || r == '_' || r == '-'
}

// RegisterListSessionsOmitsEmptyTitle records that backendID's on-disk session
// list contains untitled placeholder entries the CLI itself would not show.
// Called by the backend registry for every plugin whose Spec sets it.
func RegisterListSessionsOmitsEmptyTitle(backendID string) {
	mcpCapMu.Lock()
	defer mcpCapMu.Unlock()
	emptyTitleHidden[backendID] = true
}

// BackendListSessionsOmitsEmptyTitle reports whether untitled sessions from
// this backend should be hidden in the session drawer.
func BackendListSessionsOmitsEmptyTitle(backendID string) bool {
	mcpCapMu.RLock()
	defer mcpCapMu.RUnlock()
	return emptyTitleHidden[backendID]
}
