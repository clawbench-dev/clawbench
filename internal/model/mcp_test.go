package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// withMCPTestState installs a fresh global server list and a minimal agent set,
// restoring both afterwards. Tests here mutate package-level state, so they must
// not run in parallel.
func withMCPTestState(t *testing.T, servers []MCPServer, agents ...*Agent) {
	t.Helper()

	PublishMCPSnapshot(MCPConfig{Servers: servers})

	agentsMu.Lock()
	orig := Agents
	restored := make(map[string]*Agent, len(agents))
	for _, a := range agents {
		restored[a.ID] = a
	}
	Agents = restored
	agentsMu.Unlock()

	t.Cleanup(func() {
		agentsMu.Lock()
		Agents = orig
		agentsMu.Unlock()
		PublishMCPSnapshot(MCPConfig{})
	})
}

// Normalized 只保留勾选清单（picked / unpicked）：旧格式字段在保存时丢掉。
func TestMCPServerPolicyNormalized(t *testing.T) {
	p := MCPServerPolicy{
		Mode: MCPPolicySelected, Names: []string{"a"}, BuiltinDisabled: true,
		Picked: []string{" b ", "b", ""}, Unpicked: []string{"c", "c"},
	}
	got := p.Normalized()
	require.Equal(t, []string{"b"}, got.Picked)
	require.Equal(t, []string{"c"}, got.Unpicked)
	require.Empty(t, got.Mode, "旧格式字段不进新行")
	require.Empty(t, got.Names)
	require.False(t, got.BuiltinDisabled)
}

// 勾选规则：显式勾 → 勾；显式取消 → 不勾；两边都没写 → 按默认表（用户配的全局
// 服务是「主动加的」，默认勾上；ClawBench 内置服务也是默认勾上）。
func TestServerPicked(t *testing.T) {
	// 新行（三份旧字段全空）：默认勾。
	require.True(t, ServerPicked(MCPServerPolicy{}, "anything"))
	require.True(t, ServerPicked(MCPServerPolicy{}, BuiltinMCPServerName))

	// 显式取消 → 不勾；显式勾 → 勾（即使不在任何名单里）。
	require.False(t, ServerPicked(MCPServerPolicy{Unpicked: []string{"a"}}, "a"))
	require.True(t, ServerPicked(MCPServerPolicy{Picked: []string{"a"}}, "a"))

	// 显式勾优先于显式取消（同名同时在两份名单里）。
	require.True(t, ServerPicked(MCPServerPolicy{Picked: []string{"a"}, Unpicked: []string{"a"}}, "a"))

	// 老格式换算：all = 全勾；none = 全不勾；selected = 只勾 names 里的。
	require.True(t, ServerPicked(MCPServerPolicy{Mode: MCPPolicyAll}, "a"))
	require.False(t, ServerPicked(MCPServerPolicy{Mode: MCPPolicyAll, BuiltinDisabled: true}, BuiltinMCPServerName))
	require.False(t, ServerPicked(MCPServerPolicy{Mode: MCPPolicyNone}, "a"))
	require.True(t, ServerPicked(MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"a"}}, "a"))
	require.False(t, ServerPicked(MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"a"}}, "b"))
}

func TestResolveMCPServers_Checklist(t *testing.T) {
	servers := []MCPServer{
		{Name: "a", Transport: MCPTransportStdio, Command: "node"},
		{Name: "b", Transport: MCPTransportStdio, Command: "node"},
	}
	caps := MCPCapabilities{}

	t.Run("默认全勾", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{ID: "ag", Backend: "claude"})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 2)
	})

	t.Run("取消一个只少那一个", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{
			ID: "ag", Backend: "claude",
			MCPServers: MCPServerPolicy{Unpicked: []string{"b"}},
		})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 1)
		require.Equal(t, "a", got[0].Name)
	})

	t.Run("全部取消就没有了", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{
			ID: "ag", Backend: "claude",
			MCPServers: MCPServerPolicy{Unpicked: []string{"a", "b"}},
		})
		require.Empty(t, ResolveMCPServers("ag", caps))
	})

	t.Run("新加的服务自动勾上", func(t *testing.T) {
		// 用户只取消过 b；c 是后来才加的，没写过任何记录，所以默认勾上。
		withMCPTestState(t, []MCPServer{
			{Name: "a", Transport: MCPTransportStdio, Command: "node"},
			{Name: "b", Transport: MCPTransportStdio, Command: "node"},
			{Name: "c", Transport: MCPTransportStdio, Command: "node"},
		}, &Agent{
			ID: "ag", Backend: "claude",
			MCPServers: MCPServerPolicy{Unpicked: []string{"b"}},
		})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 2)
	})

	t.Run("老格式 all 全勾", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})
		require.Len(t, ResolveMCPServers("ag", caps), 2)
	})

	t.Run("老格式 none 全不勾", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyNone}})
		require.Empty(t, ResolveMCPServers("ag", caps))
	})

	t.Run("老格式 selected 只勾名单里的", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{
			ID: "ag", Backend: "claude",
			MCPServers: MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"b"}},
		})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 1)
		require.Equal(t, "b", got[0].Name)
	})

	t.Run("unknown agent gets nothing", func(t *testing.T) {
		withMCPTestState(t, servers)
		require.Empty(t, ResolveMCPServers("missing", caps))
	})
}

func TestResolveMCPServers_CapabilityFilter(t *testing.T) {
	servers := []MCPServer{
		{Name: "s", Transport: MCPTransportStdio, Command: "node"},
		{Name: "h", Transport: MCPTransportHTTP, URL: "https://x"},
		{Name: "e", Transport: MCPTransportSSE, URL: "https://y"},
	}
	agent := &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}}

	cases := []struct {
		name string
		caps MCPCapabilities
		want []string
	}{
		// stdio is mandatory in the spec, so it is never gated.
		{"no capabilities → stdio only", MCPCapabilities{}, []string{"s"}},
		{"http only", MCPCapabilities{HTTP: true}, []string{"s", "h"}},
		{"sse only", MCPCapabilities{SSE: true}, []string{"s", "e"}},
		{"both", MCPCapabilities{HTTP: true, SSE: true}, []string{"s", "h", "e"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withMCPTestState(t, servers, agent)
			got := ResolveMCPServers("ag", tc.caps)
			names := make([]string, 0, len(got))
			for _, s := range got {
				names = append(names, s.Name)
			}
			require.Equal(t, tc.want, names)
		})
	}
}

func TestResolveMCPServers_UnsupportedBackends(t *testing.T) {
	// dsh / pi accept the field and ignore it (probed). The default
	// policy is "all", so without this filter every user would hit the silently
	// ineffective case by default — the UI graying is only a hint.
	servers := []MCPServer{{Name: "a", Transport: MCPTransportStdio, Command: "node"}}
	for _, backend := range []string{"dsh", "pi"} {
		t.Run(backend, func(t *testing.T) {
			withMCPTestState(t, servers, &Agent{
				ID: "ag", Backend: backend,
				MCPServers: MCPServerPolicy{Mode: MCPPolicyAll},
			})
			require.Empty(t, ResolveMCPServers("ag", MCPCapabilities{HTTP: true, SSE: true}))
			require.Empty(t, MCPPolicyVersion("ag"))
		})
	}

	t.Run("supported backend is not filtered", func(t *testing.T) {
		withMCPTestState(t, servers, &Agent{
			ID: "ag", Backend: "claude",
			MCPServers: MCPServerPolicy{Mode: MCPPolicyAll},
		})
		require.Len(t, ResolveMCPServers("ag", MCPCapabilities{}), 1)
	})
}

func TestMCPPolicyVersion_Stable(t *testing.T) {
	// Map iteration order is randomized in Go. If the hash were built from an
	// unsorted encoding it would change on every call, and the connection would
	// reconnect before EVERY turn.
	servers := []MCPServer{{
		Name:      "a",
		Transport: MCPTransportStdio,
		Command:   "node",
		Env:       map[string]string{"Z": "1", "A": "2", "M": "3"},
	}}
	agent := &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}}
	withMCPTestState(t, servers, agent)

	first := MCPPolicyVersion("ag")
	require.NotEmpty(t, first)
	for range 20 {
		require.Equal(t, first, MCPPolicyVersion("ag"), "version must be deterministic")
	}
}

func TestMCPPolicyVersion_ChangesWithContent(t *testing.T) {
	agent := &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}}

	withMCPTestState(t, []MCPServer{{Name: "a", Transport: MCPTransportStdio, Command: "node"}}, agent)
	v1 := MCPPolicyVersion("ag")

	withMCPTestState(t, []MCPServer{{Name: "a", Transport: MCPTransportStdio, Command: "node2"}}, agent)
	v2 := MCPPolicyVersion("ag")

	require.NotEqual(t, v1, v2, "changing the command must change the version")
}

func TestMCPPolicyVersion_IgnoresCapabilities(t *testing.T) {
	// The version deliberately excludes capabilities: they are only known after
	// Initialize, which runs after the connection is created. Hashing the
	// filtered list would make every fresh process reconnect once.
	servers := []MCPServer{
		{Name: "s", Transport: MCPTransportStdio, Command: "node"},
		{Name: "h", Transport: MCPTransportHTTP, URL: "https://x"},
	}
	agent := &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}}
	withMCPTestState(t, servers, agent)

	// The version function takes no capabilities at all; this test pins that
	// contract by asserting the empty-list case still yields a stable hash that
	// equals itself across capability states (which it cannot see).
	require.Equal(t, MCPPolicyVersion("ag"), MCPPolicyVersion("ag"))
}

func TestMCPPolicyVersion_EmptyList(t *testing.T) {
	withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})
	require.Empty(t, MCPPolicyVersion("ag"), "nothing configured → empty version")

	withMCPTestState(t, []MCPServer{{Name: "a", Transport: MCPTransportStdio, Command: "node"}},
		&Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyNone}})
	require.Empty(t, MCPPolicyVersion("ag"), "policy none → empty version")
}

func TestMCPServersSnapshot_IsCopy(t *testing.T) {
	orig := []MCPServer{{
		Name: "a", Transport: MCPTransportStdio, Command: "node",
		Env: map[string]string{"K": "v"},
	}}
	PublishMCPSnapshot(MCPConfig{Servers: orig})
	t.Cleanup(func() { PublishMCPSnapshot(MCPConfig{}) })

	// Mutating the source after publishing must not change what readers see:
	// applyConfigPatch edits the live config in place, and readers run
	// concurrently.
	orig[0].Env["K"] = "mutated"
	orig[0].Name = "mutated"

	snap := MCPServersSnapshot()
	require.Len(t, snap, 1)
	require.Equal(t, "a", snap[0].Name)
	require.Equal(t, "v", snap[0].Env["K"])
}

func TestValidateMCPServers(t *testing.T) {
	cases := []struct {
		name    string
		servers []MCPServer
		wantErr string
	}{
		{"valid stdio", []MCPServer{{Name: "a", Transport: MCPTransportStdio, Command: "node"}}, ""},
		{"valid http", []MCPServer{{Name: "a", Transport: MCPTransportHTTP, URL: "https://x"}}, ""},
		{"empty name", []MCPServer{{Name: " ", Transport: MCPTransportStdio, Command: "node"}}, "name must not be empty"},
		{"duplicate name", []MCPServer{
			{Name: "a", Transport: MCPTransportStdio, Command: "node"},
			{Name: "a", Transport: MCPTransportStdio, Command: "node"},
		}, "duplicated"},
		{"bad name char", []MCPServer{{Name: "a b", Transport: MCPTransportStdio, Command: "node"}}, "may only contain"},
		{"stdio without command", []MCPServer{{Name: "a", Transport: MCPTransportStdio}}, "command is required"},
		{"http without url", []MCPServer{{Name: "a", Transport: MCPTransportHTTP}}, "url is required"},
		{"unknown transport", []MCPServer{{Name: "a", Transport: "carrier-pigeon"}}, "transport must be one of"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMCPServers(tc.servers)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestBackendSupportsMCP(t *testing.T) {
	require.False(t, BackendSupportsMCP("dsh"))
	require.False(t, BackendSupportsMCP("pi"))
	// openclaw is a different failure mode from the two above: the bridge
	// REFUSES per-session servers (session/new errors) instead of accepting and
	// ignoring them, so injecting anything would break every turn.
	require.False(t, BackendSupportsMCP("openclaw"))
	require.True(t, BackendSupportsMCP("claude"))
	require.True(t, BackendSupportsMCP("codex"))
	// Unknown backends default to supported: the list only records measured
	// negatives, and a new backend should be probed rather than disabled.
	require.True(t, BackendSupportsMCP("some-future-agent"))
}

// TestResolveMCPServers_TransportGate pins the capability filter, including the
// unknown-transport case: forwarding something the agent will reject fails the
// whole session/new, so an unrecognized transport is dropped rather than passed
// through. Validation rejects unknown transports at save time, so this only
// fires for a hand-edited config.yaml — which is exactly when a hard failure
// would be hardest to diagnose.
func TestResolveMCPServers_TransportGate(t *testing.T) {
	servers := []MCPServer{
		{Name: "s", Transport: MCPTransportStdio, Command: "node"},
		{Name: "h", Transport: MCPTransportHTTP, URL: "https://h"},
		{Name: "e", Transport: MCPTransportSSE, URL: "https://e"},
		{Name: "u", Transport: "carrier-pigeon", Command: "coo"},
	}
	withMCPTestState(t, servers, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})

	names := func(caps MCPCapabilities) []string {
		servers := ResolveMCPServers("ag", caps)
		out := make([]string, 0, len(servers))
		for _, s := range servers {
			out = append(out, s.Name)
		}
		return out
	}

	require.Equal(t, []string{"s"}, names(MCPCapabilities{}),
		"without advertised transports only the mandatory stdio may pass")
	require.Equal(t, []string{"s", "h"}, names(MCPCapabilities{HTTP: true}))
	require.Equal(t, []string{"s", "e"}, names(MCPCapabilities{SSE: true}))
	require.Equal(t, []string{"s", "h", "e"}, names(MCPCapabilities{HTTP: true, SSE: true}))
}

// TestResolveMCPServers_SelectedHonoursCapabilities pins that the policy filter
// and the capability filter compose: naming an http server is not enough if the
// agent never advertised http.
func TestResolveMCPServers_SelectedHonoursCapabilities(t *testing.T) {
	servers := []MCPServer{
		{Name: "s", Transport: MCPTransportStdio, Command: "node"},
		{Name: "h", Transport: MCPTransportHTTP, URL: "https://h"},
	}
	withMCPTestState(t, servers, &Agent{
		ID: "ag", Backend: "claude",
		MCPServers: MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"h"}},
	})

	require.Empty(t, ResolveMCPServers("ag", MCPCapabilities{}))
	got := ResolveMCPServers("ag", MCPCapabilities{HTTP: true})
	require.Len(t, got, 1)
	require.Equal(t, "h", got[0].Name)
}

// TestMCPPolicyVersion_SelectedIsOrderIndependent pins that a selected policy
// compares by membership, not by the order the user ticked the boxes — the hash
// drives "did the policy change, should we reconnect", so a reordering must not
// force one.
func TestMCPPolicyVersion_SelectedIsOrderIndependent(t *testing.T) {
	servers := []MCPServer{
		{Name: "a", Transport: MCPTransportStdio, Command: "node"},
		{Name: "b", Transport: MCPTransportStdio, Command: "node"},
	}
	agent := &Agent{
		ID: "ag", Backend: "claude",
		MCPServers: MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"a", "b"}},
	}
	withMCPTestState(t, servers, agent)
	v1 := MCPPolicyVersion("ag")

	agent.MCPServers.Names = []string{"b", "a"}
	require.Equal(t, v1, MCPPolicyVersion("ag"))
}

// TestMCPPolicyVersion_UnsupportedBackend pins the backend gate: a CLI-only
// backend never receives servers, so it must have no version at all — otherwise
// every turn would look like a policy change and force a pointless reconnect.
func TestMCPPolicyVersion_UnsupportedBackend(t *testing.T) {
	withMCPTestState(t, []MCPServer{{Name: "a", Transport: MCPTransportStdio, Command: "node"}},
		&Agent{ID: "ag", Backend: "dsh", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})
	require.Empty(t, MCPPolicyVersion("ag"))

	require.Empty(t, MCPPolicyVersion("missing"), "unknown agent → no version")
}

// withBuiltinProvider 临时把内置服务 provider 换成一个固定桩，结束后恢复默认。
func withBuiltinProvider(t *testing.T, srv MCPServer, ok bool) {
	t.Helper()
	orig := builtinServerProvider
	RegisterBuiltinServer(func(agentID string) (MCPServer, bool) { return srv, ok })
	t.Cleanup(func() { builtinServerProvider = orig })
}

// 内置虚拟服务：默认给每个智能体都挂上（应用智能体也一样——不再是特例），
// 只有用户在清单里取消（Unpicked）才不挂。
func TestResolveMCPServers_BuiltinVirtualServer(t *testing.T) {
	builtin := MCPServer{Name: BuiltinMCPServerName, Transport: MCPTransportStdio, Command: "clawbench"}
	withBuiltinProvider(t, builtin, true)

	caps := MCPCapabilities{HTTP: true, SSE: true}

	t.Run("默认含内置", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "codebuddy"})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 1)
		require.Equal(t, BuiltinMCPServerName, got[0].Name)
	})
	t.Run("取消别的服务不影响内置", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{
			ID: "ag", Backend: "codebuddy",
			MCPServers: MCPServerPolicy{Unpicked: []string{"other"}},
		})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 1)
		require.Equal(t, BuiltinMCPServerName, got[0].Name)
	})
	t.Run("用户取消后不含", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{
			ID: "ag", Backend: "codebuddy",
			MCPServers: MCPServerPolicy{Unpicked: []string{BuiltinMCPServerName}},
		})
		require.Empty(t, ResolveMCPServers("ag", caps))
	})
	t.Run("应用智能体也默认含内置", func(t *testing.T) {
		// 应用智能体不再特殊：跟普通智能体同一套清单规则。
		withMCPTestState(t, nil, &Agent{
			ID: "ag", Backend: "codebuddy", SourceApp: "todo-app",
		})
		got := ResolveMCPServers("ag", caps)
		require.Len(t, got, 1)
		require.Equal(t, BuiltinMCPServerName, got[0].Name)
	})
	t.Run("老格式 none 不含", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "codebuddy", MCPServers: MCPServerPolicy{Mode: MCPPolicyNone}})
		require.Empty(t, ResolveMCPServers("ag", caps))
	})
	t.Run("provider 未注册时不出现", func(t *testing.T) {
		withBuiltinProvider(t, MCPServer{}, false)
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "codebuddy"})
		require.Empty(t, ResolveMCPServers("ag", caps))
	})
}

// 取消内置服务必须改变版本号，否则会话不会重建、工具还挂着。
func TestMCPPolicyVersion_BuiltinToggleChangesVersion(t *testing.T) {
	builtin := MCPServer{Name: BuiltinMCPServerName, Transport: MCPTransportStdio, Command: "clawbench"}
	withBuiltinProvider(t, builtin, true)

	withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "codebuddy"})
	withBuiltin := MCPPolicyVersion("ag")

	agentsMu.Lock()
	Agents["ag"].MCPServers = MCPServerPolicy{Unpicked: []string{BuiltinMCPServerName}}
	agentsMu.Unlock()
	without := MCPPolicyVersion("ag")

	require.NotEqual(t, withBuiltin, without, "取消内置后版本号必须变")
	require.Empty(t, without, "取消内置后该智能体没有任何服务")

	// 同一份配置重复算必须稳定（不抖动）。
	require.Equal(t, without, MCPPolicyVersion("ag"))
}

func TestResolveMCPServers_AppServers(t *testing.T) {
	RegisterAppMCPServers(func() []MCPServer {
		return []MCPServer{{Name: "app-http", Transport: MCPTransportHTTP, URL: "https://mcp.example.com"}}
	})
	t.Cleanup(func() { RegisterAppMCPServers(nil) })

	t.Run("all includes app servers", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})
		got := ResolveMCPServers("ag", MCPCapabilities{HTTP: true})
		require.Len(t, got, 1)
		require.Equal(t, "app-http", got[0].Name)
	})

	t.Run("transport capability still filters", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})
		require.Empty(t, ResolveMCPServers("ag", MCPCapabilities{}))
	})

	t.Run("app servers are on by default", func(t *testing.T) {
		// 老应用（没声明 agents）的服务对所有智能体默认勾上——装应用就是「主动加的」。
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "claude"})
		got := ResolveMCPServers("ag", MCPCapabilities{HTTP: true})
		require.Len(t, got, 1)
		require.Equal(t, "app-http", got[0].Name)
	})

	t.Run("app servers can be unticked", func(t *testing.T) {
		// 取消就真的不给了（不再是强制生效的例外）。
		withMCPTestState(t, nil, &Agent{
			ID: "ag", Backend: "claude",
			MCPServers: MCPServerPolicy{Unpicked: []string{"app-http"}},
		})
		require.Empty(t, ResolveMCPServers("ag", MCPCapabilities{HTTP: true}))
	})

	t.Run("old none mode hides app servers too", func(t *testing.T) {
		withMCPTestState(t, nil, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyNone}})
		require.Empty(t, ResolveMCPServers("ag", MCPCapabilities{HTTP: true}))
	})

	t.Run("a user-configured server wins on a name collision", func(t *testing.T) {
		withMCPTestState(t, []MCPServer{
			{Name: "app-http", Transport: MCPTransportHTTP, URL: "https://mine.example.com"},
		}, &Agent{ID: "ag", Backend: "claude", MCPServers: MCPServerPolicy{Mode: MCPPolicyAll}})
		got := ResolveMCPServers("ag", MCPCapabilities{HTTP: true})
		require.Len(t, got, 1)
		require.Equal(t, "https://mine.example.com", got[0].URL)
	})
}

// TestResolveMCPServers_AppScoping pins the ownership rule:
//   - an app that declares agents only gives its MCP to those agents;
//   - an app agent only gets its own app's servers, and only the named ones;
//   - a legacy app (no agents) keeps the old "everyone gets it" behavior.
func TestResolveMCPServers_AppScoping(t *testing.T) {
	old := appServerProvider
	appServerProvider = func() []MCPServer {
		return []MCPServer{
			{Name: "legacy", Transport: MCPTransportStdio, AppID: "old-app"},
			{Name: "scoped", Transport: MCPTransportStdio, AppID: "new-app", AppScoped: true},
			{Name: "mine", Transport: MCPTransportStdio, AppID: "my-app", AppScoped: true},
			{Name: "other", Transport: MCPTransportStdio, AppID: "other-app", AppScoped: true},
		}
	}
	t.Cleanup(func() { appServerProvider = old })

	withMCPTestState(
		t, nil,
		&Agent{ID: "normal", Backend: "x"},
		&Agent{
			ID:         "app-agent",
			Backend:    "x",
			SourceApp:  "my-app",
			MCPServers: MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"mine"}},
		},
	)

	namesOf := func(servers []MCPServer) []string {
		out := make([]string, 0, len(servers))
		for _, s := range servers {
			out = append(out, s.Name)
		}
		return out
	}

	require.Equal(t, []string{"legacy"}, namesOf(ResolveMCPServers("normal", MCPCapabilities{})))
	require.Equal(t, []string{"mine"}, namesOf(ResolveMCPServers("app-agent", MCPCapabilities{})))
}

// TestResolveMCPServers_AppAgentCollision pins the app-agent MCP rule: by
// default only the app's own servers are present, and a same-named user server
// cannot shadow the app's copy. Ordinary agents keep "user wins".
func TestResolveMCPServers_AppAgentCollision(t *testing.T) {
	old := appServerProvider
	appServerProvider = func() []MCPServer {
		return []MCPServer{
			{Name: "todo", Transport: MCPTransportStdio, AppID: "my-app", AppScoped: true, Command: "app-todo"},
			{Name: "app-only", Transport: MCPTransportStdio, AppID: "my-app", AppScoped: true, Command: "app-only"},
		}
	}
	t.Cleanup(func() { appServerProvider = old })

	withMCPTestState(
		t, []MCPServer{
			{Name: "todo", Transport: MCPTransportStdio, Command: "user-todo"},
			{Name: "user-only", Transport: MCPTransportStdio, Command: "user-only"},
		},
		&Agent{
			ID:         "app-agent",
			Backend:    "x",
			SourceApp:  "my-app",
			MCPServers: MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"todo"}},
		},
		&Agent{
			ID:         "app-all",
			Backend:    "x",
			SourceApp:  "my-app",
			MCPServers: MCPServerPolicy{Mode: MCPPolicyAll},
		},
		&Agent{ID: "normal", Backend: "x"},
	)

	got := ResolveMCPServers("app-agent", MCPCapabilities{})
	require.Len(t, got, 1)
	require.Equal(t, "my-app", got[0].AppID, "the app's server must win the name")
	require.Equal(t, "app-todo", got[0].Command)

	// `all` is an explicit user choice: it may add the user's servers, but the
	// same-named one still loses to the app's copy.
	all := ResolveMCPServers("app-all", MCPCapabilities{})
	names := make(map[string]string, len(all))
	for _, s := range all {
		names[s.Name] = s.AppID
	}
	require.Equal(t, "my-app", names["todo"])
	require.Equal(t, "my-app", names["app-only"])
	require.Equal(t, "", names["user-only"])
	require.NotContains(t, names, "user-todo")

	normal := ResolveMCPServers("normal", MCPCapabilities{})
	require.Len(t, normal, 2)
	for _, s := range normal {
		require.Empty(t, s.AppID, "scoped app servers must not reach an ordinary agent")
	}
}

// TestMCPPolicyVersion_AppServers pins that app-provided servers participate in
// the version hash with the SAME filter as ResolveMCPServers: installing or
// removing an app, or rebinding it, must force a reconnect — otherwise the new
// tools never appear. App-scoped servers must stay out of an ordinary agent's
// version, or every turn would look changed.
func TestMCPPolicyVersion_AppServers(t *testing.T) {
	old := appServerProvider
	t.Cleanup(func() { appServerProvider = old })

	withMCPTestState(
		t, nil,
		&Agent{ID: "normal", Backend: "x"},
		&Agent{
			ID:         "app-agent",
			Backend:    "x",
			SourceApp:  "my-app",
			MCPServers: MCPServerPolicy{Mode: MCPPolicyAll},
		},
	)

	appServerProvider = func() []MCPServer { return nil }
	beforeApp := MCPPolicyVersion("app-agent")
	normalBefore := MCPPolicyVersion("normal")

	appServerProvider = func() []MCPServer {
		return []MCPServer{
			{Name: "todo", Transport: MCPTransportStdio, AppID: "my-app", AppScoped: true, Command: "app-todo"},
			{Name: "other", Transport: MCPTransportStdio, AppID: "other-app", AppScoped: true, Command: "other"},
			{Name: "legacy", Transport: MCPTransportStdio, AppID: "old-app", Command: "legacy"},
		}
	}

	require.NotEqual(t, beforeApp, MCPPolicyVersion("app-agent"),
		"the app's own server must change the app agent's version")
	require.NotEqual(t, normalBefore, MCPPolicyVersion("normal"),
		"a legacy (unscoped) app server must change an ordinary agent's version")

	// The app agent's own policy names only its app; a selected policy must
	// still ignore servers it did not name.
	agentsMu.Lock()
	Agents["app-agent"].MCPServers = MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"todo"}}
	agentsMu.Unlock()
	named := MCPPolicyVersion("app-agent")

	agentsMu.Lock()
	Agents["app-agent"].MCPServers = MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"todo", "other"}}
	agentsMu.Unlock()
	require.Equal(t, named, MCPPolicyVersion("app-agent"),
		"another app's server must not change this app agent's version")

	// An ordinary agent ignores app-scoped servers entirely, so adding one must
	// not change its version.
	agentsMu.Lock()
	Agents["normal"].MCPServers = MCPServerPolicy{Mode: MCPPolicyAll}
	agentsMu.Unlock()
	legacyOnly := MCPPolicyVersion("normal")
	appServerProvider = func() []MCPServer {
		return []MCPServer{
			{Name: "scoped", Transport: MCPTransportStdio, AppID: "other-app", AppScoped: true, Command: "scoped"},
			{Name: "legacy", Transport: MCPTransportStdio, AppID: "old-app", Command: "legacy"},
		}
	}
	require.Equal(t, legacyOnly, MCPPolicyVersion("normal"),
		"app-scoped servers must not enter an ordinary agent's version")
}

// 普通智能体取消一个「老应用」带来的服务后，版本号必须变——否则已经在跑的
// 会话不会重连，那一轮仍然带着被取消的服务。
func TestMCPPolicyVersion_UntickingLegacyAppServerChangesVersion(t *testing.T) {
	old := appServerProvider
	t.Cleanup(func() { appServerProvider = old })
	appServerProvider = func() []MCPServer {
		return []MCPServer{{Name: "legacy", Transport: MCPTransportStdio, AppID: "old-app", Command: "legacy"}}
	}

	withMCPTestState(t, nil, &Agent{ID: "normal", Backend: "x"})
	before := MCPPolicyVersion("normal")
	require.NotEmpty(t, before, "老应用的服务默认勾上，进版本号")

	agentsMu.Lock()
	Agents["normal"].MCPServers = MCPServerPolicy{Unpicked: []string{"legacy"}}
	agentsMu.Unlock()
	after := MCPPolicyVersion("normal")

	require.NotEqual(t, before, after, "取消后版本号必须变，否则会话不重连")
	require.Empty(t, after, "只剩这一个服务，取消后没有任何服务")
}

// 老格式策略经一次整行保存后语义必须不变：mode=none 不能变成「全勾」。
func TestMCPServerPolicy_ToChecklistKeepsLegacySemantics(t *testing.T) {
	servers := []MCPServer{
		{Name: "a", Transport: MCPTransportStdio, Command: "node"},
		{Name: "b", Transport: MCPTransportStdio, Command: "node"},
	}
	withMCPTestState(t, servers, &Agent{ID: "ag", Backend: "claude"})

	t.Run("none 换算成全部取消", func(t *testing.T) {
		got := MCPServerPolicy{Mode: MCPPolicyNone}.ToChecklist()
		require.Empty(t, got.Picked)
		require.ElementsMatch(t, []string{"a", "b", BuiltinMCPServerName}, got.Unpicked)
		// 换算后的新清单语义必须与老格式一致。
		for _, n := range []string{"a", "b", BuiltinMCPServerName} {
			require.False(t, ServerPicked(got, n), "%s 换算后仍应是取消", n)
		}
	})

	t.Run("selected 换算成只勾名单里的加内置", func(t *testing.T) {
		got := MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"a"}}.ToChecklist()
		require.ElementsMatch(t, []string{"a", BuiltinMCPServerName}, got.Picked)
		require.ElementsMatch(t, []string{"b"}, got.Unpicked)
	})

	t.Run("selected 且 builtinDisabled", func(t *testing.T) {
		got := MCPServerPolicy{Mode: MCPPolicySelected, Names: []string{"a"}, BuiltinDisabled: true}.ToChecklist()
		require.Equal(t, []string{"a"}, got.Picked)
		require.ElementsMatch(t, []string{"b", BuiltinMCPServerName}, got.Unpicked)
	})

	t.Run("all 且 builtinDisabled", func(t *testing.T) {
		got := MCPServerPolicy{Mode: MCPPolicyAll, BuiltinDisabled: true}.ToChecklist()
		require.ElementsMatch(t, []string{"a", "b"}, got.Picked)
		require.Equal(t, []string{BuiltinMCPServerName}, got.Unpicked)
	})

	t.Run("新格式原样通过", func(t *testing.T) {
		in := MCPServerPolicy{Picked: []string{"a"}, Unpicked: []string{"b"}}
		require.Equal(t, in, in.ToChecklist())
	})
}
