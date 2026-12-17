//go:build integration

package ai

// mcpProbeBackend 描述一个待探测的 ACP 后端。
//
// Args 是完整的 spawn 命令。刻意与 internal/ai/backends/*/register.go 的
// AcpCommand 保持一致 —— 本包不能 import backends（backends import 本包，
// 会形成环），表内命令需与 register.go 手工保持一致。
//
// 本表与它的唯一消费者（acp_mcp_probe_*_integration_test.go）同带 integration
// tag：无 tag 的常规 `go test ./internal/ai/` 里没有任何代码读它，留着会让
// `unused` 报这两项未使用。
type mcpProbeBackend struct {
	ID string
	// Args is the full spawn command (command + args).
	Args []string
	// CLI is the binary the adapter needs to reach its engine. Empty means
	// "only check Args[0]" (npx bridges whose engine is bundled).
	CLI string
}

// mcpProbeBackends covers every backend that declares an AcpCommand today.
var mcpProbeBackends = []mcpProbeBackend{
	{ID: "claude", Args: []string{"npx", "-y", "@agentclientprotocol/claude-agent-acp@latest"}, CLI: "claude"},
	{ID: "codex", Args: []string{"npx", "-y", "@agentclientprotocol/codex-acp@latest"}, CLI: "codex"},
	{ID: "codebuddy", Args: []string{"codebuddy", "--acp"}, CLI: "codebuddy"},
	{ID: "qoder", Args: []string{"qodercli", "--acp"}, CLI: "qodercli"},
	{ID: "qodercn", Args: []string{"qoderclicn", "--acp"}, CLI: "qoderclicn"},
	{ID: "kimi", Args: []string{"kimi", "acp"}, CLI: "kimi"},
	{ID: "opencode", Args: []string{"opencode", "acp"}, CLI: "opencode"},
	{ID: "mimo", Args: []string{"mimo", "acp"}, CLI: "mimo"},
	{ID: "grok", Args: []string{"grok", "agent", "stdio"}, CLI: "grok"},
	{ID: "cursor", Args: []string{"cursor-agent", "acp"}, CLI: "cursor-agent"},
	{ID: "commandcode", Args: []string{"cmdc", "acp"}, CLI: "cmdc"},
	{ID: "hermes", Args: []string{"hermes", "acp"}, CLI: "hermes"},
	{ID: "dsh", Args: []string{"dsh", "--profile", "acp"}, CLI: "dsh"},
	{ID: "pi", Args: []string{"npx", "-y", "pi-acp@latest"}, CLI: "pi"},
	// omp ships its own ACP server (no bridge). It advertises mcpCapabilities
	// {http, sse} and wires session/new, session/load and session/resume through
	// the same #configureMcpServers path, so MCP is expected to work; a real
	// injected server has not been measured yet.
	{ID: "omp", Args: []string{"omp", "acp"}, CLI: "omp"},
	{ID: "antigravity", Args: []string{"agy", "acp"}, CLI: "agy"},
	{ID: "zcode", Args: []string{"npx", "-y", "zcode-acp-server"}},
	// openclaw is already MEASURED as unsupported (2026-10-24): the bridge
	// refuses per-session mcpServers outright, so session/new fails rather than
	// silently ignoring the field. It stays in the table so the guard still
	// catches an AcpCommand change, and so a future re-probe notices if the
	// bridge ever starts accepting the field.
	{ID: "openclaw", Args: []string{"openclaw", "acp"}, CLI: "openclaw"},
	// Added with the 2026-11-24 backend batch. Only copilot and minimax were
	// MEASURED with an injected server (both attach it and call its tool in the
	// first turn, see docs/dev/*_acp_probe_results.md). qwen, cline, kiro and
	// trae are listed so the drift guard covers their AcpCommand; their MCP
	// behavior is still unverified (kiro advertises http/sse only once a
	// credential is present, and trae has no obtainable binary).
	{ID: "qwen", Args: []string{"qwen", "--acp"}, CLI: "qwen"},
	{ID: "cline", Args: []string{"cline", "--acp"}, CLI: "cline"},
	{ID: "copilot", Args: []string{"copilot", "--acp"}, CLI: "copilot"},
	{ID: "minimax", Args: []string{"mcode", "acp"}, CLI: "mcode"},
	{ID: "kiro", Args: []string{"kiro-cli", "acp", "--agent-engine=v3"}, CLI: "kiro-cli"},
	{ID: "trae", Args: []string{"traecli", "acp", "serve"}, CLI: "traecli"},
	{ID: "doubao", Args: []string{"doubao", "--acp"}, CLI: "doubao"},
}
