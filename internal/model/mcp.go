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
var builtinServerProvider = func() (MCPServer, bool) { return MCPServer{}, false }

// RegisterBuiltinServer 由 mcpserver 在 init() 里调用，提供内置服务的构造。
//
// 必须在 ResolveMCPServers 第一次被调用之前完成——init() 满足这个时序
// （包初始化先于 main）。未注册时内置服务不会出现，是安全的降级。
func RegisterBuiltinServer(fn func() (MCPServer, bool)) {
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

// MCPPolicyMode is how an agent decides which global servers it receives.
type MCPPolicyMode string

const (
	// MCPPolicyAll enables every server in the global list. This is the
	// default because an empty global list makes it a no-op, so the default is
	// safe and the user does not have to tick each agent after adding a server.
	MCPPolicyAll MCPPolicyMode = "all"
	// MCPPolicyNone disables MCP entirely for the agent.
	MCPPolicyNone MCPPolicyMode = "none"
	// MCPPolicySelected enables only the servers named in Names.
	MCPPolicySelected MCPPolicyMode = "selected"
)

// MCPServerPolicy is an agent's MCP enablement policy.
//
// Only the policy is persisted per agent — never the definitions.
type MCPServerPolicy struct {
	Mode MCPPolicyMode `json:"mode"`
	// Names is consulted only when Mode is MCPPolicySelected.
	Names []string `json:"names"`
	// BuiltinDisabled records that the user unticked the built-in clawbench
	// server for this agent. The built-in server is on by default for every
	// non-app agent (see builtinEnabledFor); this flag is the only way the user
	// turns it off. Zero value = on.
	BuiltinDisabled bool `json:"builtinDisabled,omitempty"`
}

// Normalized returns the policy with its zero value resolved.
//
// An empty Mode means MCPPolicyAll. The zero value must NOT mean "none":
// a failed unmarshal or a row written before this column existed would then
// silently strip MCP from every agent, which is indistinguishable from "the
// feature is broken".
func (p MCPServerPolicy) Normalized() MCPServerPolicy {
	switch p.Mode {
	case MCPPolicyAll, MCPPolicyNone, MCPPolicySelected:
		return p
	default:
		return MCPServerPolicy{Mode: MCPPolicyAll, Names: p.Names, BuiltinDisabled: p.BuiltinDisabled}
	}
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

	policy := agent.MCPServers.Normalized()
	if policy.Mode == MCPPolicyNone {
		return nil
	}
	allowed := allowedSet(policy)
	seen := make(map[string]bool)
	var out []MCPServer
	if agent.SourceApp != "" {
		out = appAgentServers(agent.SourceApp, appServerProvider(), MCPServersSnapshot(), policy, allowed, caps, seen)
	} else {
		out = userServers(MCPServersSnapshot(), appServerProvider(), policy, allowed, caps, seen)
	}
	// 内置服务是虚拟的：不在用户配置里。默认给每个非应用智能体都挂上，
	// 只有用户在智能体的 MCP 列表里取消（BuiltinDisabled）才不挂。
	// 它是 stdio，永远满足传输能力门。
	if builtinEnabledFor(agent, policy) {
		if s, ok := builtinServerProvider(); ok {
			out = append(out, s)
		}
	}
	return out
}

// appAgentServers resolves the list for an app agent: its own app's servers
// come FIRST, so a same-named user server cannot shadow the app's built-in one.
// The default policy is `selected` with only the app's names, so user servers
// are not included at all; `all` is an explicit user choice and may add theirs
// (except where the app already won the name).
func appAgentServers(appID string, appServers, servers []MCPServer, policy MCPServerPolicy, allowed map[string]bool, caps MCPCapabilities, seen map[string]bool) []MCPServer {
	out := make([]MCPServer, 0, len(servers)+1)
	for _, s := range appServers {
		if s.AppID != appID {
			continue
		}
		if policy.Mode == MCPPolicySelected && !allowed[s.Name] {
			continue
		}
		if !transportAllowed(s.Transport, caps) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	for _, s := range servers {
		if policy.Mode == MCPPolicySelected && !allowed[s.Name] {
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
func userServers(servers, appServers []MCPServer, policy MCPServerPolicy, allowed map[string]bool, caps MCPCapabilities, seen map[string]bool) []MCPServer {
	out := make([]MCPServer, 0, len(servers)+1)
	for _, s := range servers {
		if policy.Mode == MCPPolicySelected && !allowed[s.Name] {
			continue
		}
		if !transportAllowed(s.Transport, caps) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	for _, s := range appServers {
		if seen[s.Name] || s.AppScoped || !transportAllowed(s.Transport, caps) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	return out
}

// allowedSet turns a `selected` policy's names into a lookup set.
func allowedSet(policy MCPServerPolicy) map[string]bool {
	allowed := map[string]bool{}
	if policy.Mode == MCPPolicySelected {
		for _, n := range policy.Names {
			allowed[n] = true
		}
	}
	return allowed
}

// builtinEnabledFor 判断内置虚拟服务是否应该出现在这个智能体上。
//
// 默认**都挂**：第三方 CLI 智能体一装上 ClawBench 就能用内置工具，用户想关
// 就在该智能体的 MCP 列表里取消（记 BuiltinDisabled）。
//
//   - 应用智能体（SourceApp 非空）不挂：它的 MCP 由应用清单决定，
//     清单没点名就不能给（见 docs/spec/features/hosted-apps.md）。
//   - 用户取消过（BuiltinDisabled）→ 不挂；
//   - none 策略在前面已提前返回，到不了这里。
func builtinEnabledFor(agent *Agent, policy MCPServerPolicy) bool {
	if agent != nil && agent.SourceApp != "" {
		return false
	}
	return !policy.BuiltinDisabled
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

	policy := agent.MCPServers.Normalized()
	if policy.Mode == MCPPolicyNone {
		return ""
	}

	selected := versionServers(agent, policy, allowedSet(policy))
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
func versionServers(agent *Agent, policy MCPServerPolicy, allowed map[string]bool) []MCPServer {
	servers := MCPServersSnapshot()
	selected := make([]MCPServer, 0, len(servers)+1)
	seen := make(map[string]bool, len(servers))
	for _, s := range servers {
		if policy.Mode == MCPPolicySelected && !allowed[s.Name] {
			continue
		}
		seen[s.Name] = true
		selected = append(selected, s)
	}
	// 应用服务也要进版本号，否则装 / 卸应用、改绑定不会触发重连，工具一直不出现。
	for _, s := range appServerProvider() {
		if !includeAppServerInVersion(agent, s, policy, allowed, seen) {
			continue
		}
		seen[s.Name] = true
		selected = append(selected, s)
	}
	// 内置服务的开关状态必须进版本号，否则用户取消/恢复后版本不变、会话不重建。
	// 它的配置是稳定的（同一可执行文件路径），所以只要 provider 每次返回相同
	// 内容，版本就不会每轮抖动。
	if builtinEnabledFor(agent, policy) {
		if s, ok := builtinServerProvider(); ok {
			selected = append(selected, s)
		}
	}
	return selected
}

// includeAppServerInVersion applies the app-server filter for the version hash.
func includeAppServerInVersion(agent *Agent, s MCPServer, policy MCPServerPolicy, allowed, seen map[string]bool) bool {
	if seen[s.Name] {
		return false
	}
	if agent.SourceApp != "" {
		if s.AppID != agent.SourceApp {
			return false
		}
		return policy.Mode != MCPPolicySelected || allowed[s.Name]
	}
	return !s.AppScoped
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
