// Package mcptools adapts MCP servers to the built-in agent's tool interface.
//
// The adapter is deliberately thin: it renames, caps and maps results. The
// protocol lives in internal/mcp, and the tool loop stays unaware that MCP
// exists — it sees a tools.Tool like read or bash.
//
// Two things are NOT thin and must stay here:
//
//   - Names are namespaced and sanitized. Providers cap tool names at 64
//     characters from [A-Za-z0-9_-], and MCP servers are free to publish
//     anything (dots, spaces, CJK). Passing those through is a 400 the user
//     cannot diagnose.
//   - A tool list is capped. Every tool's schema is sent with every model call;
//     a server with 400 tools would spend the whole context window on
//     declarations.
package mcptools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/mcp"
	"clawbench/internal/model"
)

const (
	// maxToolNameLen is the strictest provider limit (OpenAI's function name).
	maxToolNameLen = 64
	// maxDescriptionRunes bounds the schema description. MCP descriptions are
	// sometimes a whole README; the model needs the first useful sentence.
	maxDescriptionRunes = 1024
	// maxSnippetRunes bounds the one-line entry in the system prompt's tool
	// list, which lists every tool.
	maxSnippetRunes = 80
	// maxTools bounds how many MCP tools from external servers are attached in
	// one turn. The built-in clawbench server does not count against it: its
	// tools are all platform-provided and already individually switchable in
	// settings, so capping them only made the tail of the list (by name) vanish
	// for the model.
	maxTools = 100
)

// Server is the slice of one connected MCP server this package needs.
//
// An interface rather than *mcp.Session so the adapter can be tested without a
// process or an HTTP server.
type Server interface {
	ServerName() string
	Tools() []mcp.ToolDef
	Call(ctx context.Context, tool string, args json.RawMessage) (mcp.CallResult, error)
}

// FromBundle converts a pool bundle into servers for Build.
func FromBundle(b *mcp.Bundle) []Server {
	if b == nil {
		return nil
	}
	out := make([]Server, 0, len(b.Servers))
	for _, cs := range b.Servers {
		if cs != nil {
			out = append(out, cs)
		}
	}
	return out
}

// Build turns connected servers into tools the agent loop can call.
//
// supportsVision decides whether an image result is handed to the model or
// replaced with a note: sending an image to a text-only model produces a 400
// the user cannot diagnose.
//
// Tools are taken round-robin across external servers. Filling server by
// server would let one large server consume the whole cap, leaving the servers
// after it with no tools at all — the user would see a configured server that
// silently does nothing. Round-robin guarantees every server gets a share, and
// the note names the ones that were cut off. Tools of the built-in clawbench
// server are always attached in full and do not use a slot.
func Build(servers []Server, supportsVision bool) ([]tools.Tool, []string) {
	type source struct {
		server  Server
		defs    []mcp.ToolDef
		builtin bool
	}
	sources := make([]source, 0, len(servers))
	for _, srv := range servers {
		defs := srv.Tools()
		if len(defs) > 0 {
			sources = append(sources, source{
				server:  srv,
				defs:    defs,
				builtin: srv.ServerName() == model.BuiltinMCPServerName,
			})
		}
	}

	var (
		out  []tools.Tool
		used = make(map[string]bool)
		took = make([]int, len(sources))
		// capped counts tools taken from external servers only.
		capped int
	)
	for {
		progressed := false
		for i := range sources {
			if took[i] >= len(sources[i].defs) {
				continue
			}
			if !sources[i].builtin && capped >= maxTools {
				continue
			}
			def := sources[i].defs[took[i]]
			took[i]++
			name := uniqueName(used, sources[i].server.ServerName(), def.Name)
			out = append(out, &tool{
				server:  sources[i].server.ServerName(),
				srv:     sources[i].server,
				def:     def,
				name:    name,
				vision:  supportsVision,
				builtin: sources[i].builtin,
			})
			if !sources[i].builtin {
				capped++
			}
			progressed = true
		}
		if !progressed {
			break
		}
	}

	var truncated []string
	for i := range sources {
		if took[i] < len(sources[i].defs) {
			truncated = append(truncated, sources[i].server.ServerName())
		}
	}
	if len(truncated) == 0 {
		return out, nil
	}
	sort.Strings(truncated)
	return out, []string{fmt.Sprintf(
		"only the first %d MCP tools from external servers are available; these servers have more: %s. "+
			"narrow the agent's MCP selection to expose the rest.",
		maxTools, strings.Join(truncated, ", "),
	)}
}

// tool is one MCP tool exposed to the loop.
type tool struct {
	server  string
	srv     Server
	def     mcp.ToolDef
	name    string
	vision  bool
	builtin bool
}

func (t *tool) Name() string { return t.name }

func (t *tool) Snippet() string {
	if s := firstLine(t.def.Description); s != "" {
		return truncateTrimmed(s, maxSnippetRunes)
	}
	return fmt.Sprintf("%q tool from the %q MCP server", t.def.Name, t.server)
}

// Guidelines returns nil: MCP tools have no shared footguns. The boundary rule
// (these tools reach outside the working directory) is stated once in the
// prompt's rules section, not repeated per tool.
func (t *tool) Guidelines() []string { return nil }

// Deferred marks EXTERNAL MCP tools as declared on demand: the prompt lists
// them by name and snippet, and tool_search loads the full parameter schema
// when the model asks for it. A session with dozens of third-party tools
// otherwise spends thousands of tokens per model call just on declarations.
//
// The built-in clawbench server is NOT deferred: its tools are platform tools
// used every turn (todo, tasks, workflows) and are already individually
// switchable in settings, so loading each of them through a search round trip
// would only add latency.
func (t *tool) Deferred() bool { return !t.builtin }

func (t *tool) Spec() tools.Spec {
	return tools.Spec{
		Name:        t.name,
		Description: t.description(),
		Parameters:  schema(t.def.InputSchema),
	}
}

func (t *tool) description() string {
	d := strings.TrimSpace(t.def.Description)
	if d == "" {
		d = fmt.Sprintf("MCP tool %q provided by the %q server.", t.def.Name, t.server)
	}
	return truncateTrimmed(d, maxDescriptionRunes)
}

func (t *tool) Run(env tools.Env, raw json.RawMessage) tools.Result {
	ctx := env.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	// 把「哪一次对话在调这个工具」塞进参数里带给 MCP 服务端。
	//
	// 这是唯一能把调用方身份传给外部进程的路：MCP 协议只传工具名和参数，
	// 而审计要记到具体哪一次对话。参数名带 clawbench_ 前缀，接收方读出来之后
	// 自己摘掉再往下传，模型看不到也不需要知道。环境里没有这两项时不注入
	// （后台回合、测试里直接构造的 Env），接收方必须容忍缺省。
	raw = withCallerContext(raw, env.SessionID, env.AgentID)

	res, err := t.srv.Call(ctx, t.def.Name, raw)
	if err != nil {
		// A cancelled turn is not a tool failure the model should retry; saying
		// so stops it from immediately calling the same tool again.
		if ctx.Err() != nil {
			return tools.Result{
				Text:    fmt.Sprintf("MCP tool %s.%s was cancelled.", t.server, t.def.Name),
				IsError: true,
			}
		}
		return tools.Result{
			Text:    fmt.Sprintf("MCP tool %s.%s failed: %v", t.server, t.def.Name, err),
			IsError: true,
		}
	}

	text := res.Text
	var image *tools.Image
	if len(res.Images) > 0 {
		if t.vision {
			image = &tools.Image{MediaType: res.Images[0].MediaType, Data: res.Images[0].Data}
			if len(res.Images) > 1 {
				text += fmt.Sprintf("\n(%d more image(s) were returned and are not shown.)", len(res.Images)-1)
			}
		} else {
			text += fmt.Sprintf("\n(The tool returned %d image(s); this model cannot view images.)", len(res.Images))
		}
	}
	if strings.TrimSpace(text) == "" {
		text = "(the tool returned no output)"
	}

	return tools.Result{
		Text:    text,
		Image:   image,
		IsError: res.IsError,
		Display: t.server + " · " + t.def.Name,
	}
}

// 调用方身份注入用的参数名。接收方（MCP 服务端）读完要自己摘掉。
const (
	callerSessionKey = "clawbench_session_id"
	callerAgentKey   = "clawbench_agent_id"
)

// withCallerContext 把会话与专家标识塞进工具参数。
//
// 两项都为空时原样返回（不解析、不重编码），免得给每一次普通工具调用都多一次
// 序列化。参数不是合法 JSON 对象时也原样返回——那是模型给错了参数，让服务端
// 照常报错比在这里吞掉更清楚。
func withCallerContext(raw json.RawMessage, sessionID, agentID string) json.RawMessage {
	if sessionID == "" && agentID == "" {
		return raw
	}
	obj := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return raw
		}
	}
	if sessionID != "" {
		obj[callerSessionKey] = sessionID
	}
	if agentID != "" {
		obj[callerAgentKey] = agentID
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// uniqueName builds a provider-safe name and resolves collisions.
func uniqueName(used map[string]bool, server, tool string) string {
	base := tools.MCPNamePrefix + sanitize(server) + "__" + sanitize(tool)
	name := truncateName(base)
	if !used[name] {
		used[name] = true
		return name
	}
	for i := 2; ; i++ {
		suffix := fmt.Sprintf("_%d", i)
		candidate := truncateWithSuffix(base, suffix)
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
}

// sanitize keeps the characters every provider accepts. Replacing rather than
// dropping keeps two different names from collapsing into the same string in a
// way the collision suffix would hide.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "tool"
	}
	return out
}

func truncateName(s string) string {
	if len(s) <= maxToolNameLen {
		return s
	}
	return s[:maxToolNameLen]
}

// truncateWithSuffix shortens base so that base+suffix fits the provider limit.
func truncateWithSuffix(base, suffix string) string {
	limit := maxToolNameLen - len(suffix)
	if limit < 1 {
		limit = 1
	}
	if len(base) > limit {
		base = base[:limit]
	}
	return base + suffix
}

// schema copies the server's declaration, dropping keys some gateways reject.
//
// The copy matters: ToolDef is shared across turns, and mutating it in place
// would leak the sanitized version into the next Build.
func schema(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	delete(out, "$schema")
	delete(out, "$id")
	delete(out, "title")
	if _, ok := out["type"]; !ok {
		out["type"] = "object"
	}
	return out
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// truncateTrimmed cuts s to limit runes and trims whitespace from the cut head,
// so a snippet does not end on a half-word space before the ellipsis.
func truncateTrimmed(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return strings.TrimSpace(string(runes[:limit])) + "…"
}
