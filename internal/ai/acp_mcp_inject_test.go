package ai

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// toACPMcpServers is where the config shape meets the SDK shape. The two differ
// (maps vs name/value slices), and the SDK marshals Args/Env/Headers WITHOUT
// omitempty — a nil slice becomes JSON null and strict consumers reject the
// whole session/new. These tests pin both the conversion and the nil handling.

func TestToACPMcpServers_Stdio(t *testing.T) {
	got := toACPMcpServers([]model.MCPServer{{
		Name:      "srv",
		Transport: model.MCPTransportStdio,
		Command:   "node",
		Args:      []string{"a.js"},
		Env:       map[string]string{"B": "2", "A": "1"},
	}})
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Stdio)
	require.Nil(t, got[0].Http)
	require.Nil(t, got[0].Sse)
	require.Equal(t, "srv", got[0].Stdio.Name)
	require.Equal(t, "node", got[0].Stdio.Command)
	require.Equal(t, []string{"a.js"}, got[0].Stdio.Args)
	// Sorted by name so the wire payload is deterministic.
	require.Equal(t, []acp.EnvVariable{{Name: "A", Value: "1"}, {Name: "B", Value: "2"}}, got[0].Stdio.Env)
}

func TestToACPMcpServers_EmptySlicesNotNull(t *testing.T) {
	// A stdio server with no args/env must still marshal arrays, not null:
	// codex-acp validates `args`/`env` as arrays and rejects the request
	// otherwise.
	got := toACPMcpServers([]model.MCPServer{{
		Name: "srv", Transport: model.MCPTransportStdio, Command: "node",
	}})
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Stdio.Args)
	require.NotNil(t, got[0].Stdio.Env)
	require.Empty(t, got[0].Stdio.Args)
	require.Empty(t, got[0].Stdio.Env)
}

func TestToACPMcpServers_HTTPAndSSE(t *testing.T) {
	got := toACPMcpServers([]model.MCPServer{
		{
			Name: "h", Transport: model.MCPTransportHTTP, URL: "https://h/mcp",
			Headers: map[string]string{"Authorization": "Bearer x"},
		},
		{Name: "s", Transport: model.MCPTransportSSE, URL: "https://s/sse"},
	})
	require.Len(t, got, 2)

	require.NotNil(t, got[0].Http)
	require.Equal(t, "h", got[0].Http.Name)
	require.Equal(t, "http", got[0].Http.Type)
	require.Equal(t, "https://h/mcp", got[0].Http.Url)
	require.Equal(t, []acp.HttpHeader{{Name: "Authorization", Value: "Bearer x"}}, got[0].Http.Headers)

	require.NotNil(t, got[1].Sse)
	require.Equal(t, "sse", got[1].Sse.Type)
	require.NotNil(t, got[1].Sse.Headers, "headers must be [] not null")
	require.Empty(t, got[1].Sse.Headers)
}

func TestToACPMcpServers_UnknownTransportDropped(t *testing.T) {
	// Validation rejects unknown transports at save time, so this only fires for
	// a hand-edited config.yaml. Dropping beats forwarding something the agent
	// will reject.
	got := toACPMcpServers([]model.MCPServer{{Name: "x", Transport: "carrier-pigeon"}})
	require.Empty(t, got)
}

// TestToACPMcpServers_EmptyIsNonNilSlice pins the difference between "no
// servers" and "null".
//
// The SDK field is `json:"mcpServers"` WITHOUT omitempty and every request
// type's Validate() rejects nil with "mcpServers is required". Returning nil
// here serializes to null and breaks session/new, load and resume for every
// agent that has no MCP servers — i.e. the default configuration.
func TestToACPMcpServers_EmptyIsNonNilSlice(t *testing.T) {
	for _, in := range [][]model.MCPServer{nil, {}} {
		got := toACPMcpServers(in)
		require.NotNil(t, got, "must be an empty slice, not nil")
		require.Empty(t, got)

		// The real assertion: it must survive the SDK's own validation.
		req := acp.LoadSessionRequest{Cwd: "/tmp", McpServers: got}
		require.NoError(t, req.Validate(), "the SDK rejects a nil mcpServers list")
	}
}

// A connection without an agent (or with an unidentified one) must resolve to
// "no servers" and "no version" rather than panicking on a nil agent or
// hashing an empty id.
func TestACPMcpServersForSession_NilAgent(t *testing.T) {
	conn := &ACPConn{}
	require.Nil(t, conn.mcpServersForSession())
	require.Empty(t, conn.mcpPolicyVersion())

	conn.agent = &model.Agent{}
	require.Nil(t, conn.mcpServersForSession())
	require.Empty(t, conn.mcpPolicyVersion())
}

// mcpServersForSession 走 ResolveMCPServers 统一策略：内置 clawbench 是虚拟服务，
// all 策略含它；selected 勾了才含；selected 没勾不含；none 不含。
func TestMCPServersForSession_BuiltinFollowsPolicy(t *testing.T) {
	const id = "acp-inject-builtin-test"
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	if model.Agents == nil {
		model.Agents = map[string]*model.Agent{}
	}
	origAgent, had := model.Agents[id]
	model.Agents[id] = &model.Agent{ID: id, Backend: "codebuddy"}
	t.Cleanup(func() {
		model.DataDir = origDataDir
		if had {
			model.Agents[id] = origAgent
		} else {
			delete(model.Agents, id)
		}
		model.PublishMCPSnapshot(model.MCPConfig{})
	})
	model.PublishMCPSnapshot(model.MCPConfig{}) // 全局里没有同名服务
	// ai 包不 import mcpserver，生产里的 provider 由 mcpserver.init() 注册；
	// 单测二进制里没有它，这里注册一个桩。
	model.RegisterBuiltinServer(func() (model.MCPServer, bool) {
		return model.MCPServer{Name: model.BuiltinMCPServerName, Transport: model.MCPTransportStdio, Command: "clawbench"}, true
	})
	t.Cleanup(func() {
		model.RegisterBuiltinServer(func() (model.MCPServer, bool) { return model.MCPServer{}, false })
	})

	names := func(servers []acp.McpServer) []string {
		var out []string
		for _, s := range servers {
			switch {
			case s.Stdio != nil:
				out = append(out, s.Stdio.Name)
			case s.Http != nil:
				out = append(out, s.Http.Name)
			case s.Sse != nil:
				out = append(out, s.Sse.Name)
			}
		}
		return out
	}
	conn := &ACPConn{agent: model.Agents[id]}

	model.Agents[id].MCPServers = model.MCPServerPolicy{Mode: model.MCPPolicyAll}
	require.Contains(t, names(conn.mcpServersForSession()), model.BuiltinMCPServerName, "all 策略含内置服务")

	model.Agents[id].MCPServers = model.MCPServerPolicy{Mode: model.MCPPolicySelected, Names: []string{"other"}}
	require.NotContains(t, names(conn.mcpServersForSession()), model.BuiltinMCPServerName, "selected 未勾选不含")

	model.Agents[id].MCPServers = model.MCPServerPolicy{Mode: model.MCPPolicySelected, Names: []string{model.BuiltinMCPServerName}}
	require.Contains(t, names(conn.mcpServersForSession()), model.BuiltinMCPServerName, "selected 勾选后含")

	model.Agents[id].MCPServers = model.MCPServerPolicy{Mode: model.MCPPolicyNone}
	require.NotContains(t, names(conn.mcpServersForSession()), model.BuiltinMCPServerName, "none 不含")
}
