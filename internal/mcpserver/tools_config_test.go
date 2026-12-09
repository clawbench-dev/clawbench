package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// configToolEnv 起一个假主进程，同时提供 GET /api/config、PATCH /api/config、
// GET /api/agents、PATCH /api/agents，并记录每个请求体供断言。
type configToolEnv struct {
	gw *Gateway

	mu       sync.Mutex
	config   map[string]any // 当前「已保存」的完整配置
	agents   []map[string]any
	patched  []map[string]any // 每次 PATCH /api/config 的请求体原文
	agentPat []map[string]any // 每次 PATCH /api/agents 的请求体原文
}

func newConfigToolEnv(t *testing.T, cfg map[string]any, agents []map[string]any) *configToolEnv {
	t.Helper()
	dir := t.TempDir()
	env := &configToolEnv{config: cfg, agents: agents}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		defer env.mu.Unlock()
		require.Equal(t, "tok-config", r.Header.Get("X-ClawBench-MCP-Token"))

		switch {
		case r.URL.Path == "/api/config" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(env.config)
		case r.URL.Path == "/api/config" && r.Method == http.MethodPatch:
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			env.patched = append(env.patched, body)
			// 假主进程按「整份覆盖」保存，好让「请求体里缺了字段」必然暴露。
			env.config = body
			_ = json.NewEncoder(w).Encode(map[string]any{"needs_restart": false})
		case r.URL.Path == "/api/agents" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"agents": env.agents})
		case r.URL.Path == "/api/agents" && r.Method == http.MethodPatch:
			// 修改智能体只有这一个端点，id 在 body 里；路径必须是精确的
			// /api/agents，写错成 /api/agents/{id} 时下面的 default 分支会 404。
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			env.agentPat = append(env.agentPat, body)
			id, _ := body["id"].(string)
			for i := range env.agents {
				if env.agents[i]["id"] == id {
					env.agents[i]["mcpServers"] = body["mcp_servers"]
					// 真实接口回的是整条 agent；这里只需 id/name/backend/mcpServers。
					_ = json.NewEncoder(w).Encode(env.agents[i])
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok-config"))
	env.gw = NewGateway(srv.URL, dir)
	return env
}

// connectConfigTools 注册配置类工具并接一个客户端；服务端与客户端跑在同一个 ctx 上，
// 结构同 server_test.go 里 srv.Run + client.Connect 的组合。
//
// 只注册本模块的两组注册函数，而不是 registerAll：其它模块写的 jsonschema tag
// 有破绽时（如以 `word=` 开头会让 SDK panic）会连累本模块的测试，本测试也不该
// 替它们守门。
func connectConfigTools(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "clawbench", Version: "test"}, nil)
	toolsConfig(srv, gw)
	toolsAgentMCPPolicy(srv, gw)

	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = srv.Run(ctx, st)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// callConfigTool 用内存传输走一遍完整的 MCP 协议再调用工具，返回结构化结果。
func callConfigTool(t *testing.T, gw *Gateway, name string, args any) (map[string]any, *mcp.CallToolResult) {
	t.Helper()
	session := connectConfigTools(t, gw)

	params := &mcp.CallToolParams{Name: name}
	if args != nil {
		raw, err := json.Marshal(args)
		require.NoError(t, err)
		params.Arguments = json.RawMessage(raw)
	}
	res, err := session.CallTool(context.Background(), params)
	require.NoError(t, err)

	if res.IsError {
		return nil, res
	}
	return decodeForTest(t, res), res
}

// sampleConfig 是一份完整的 GET /api/config 快照。除了 mcp.servers，它还带着
// 一堆「模型绝不能碰」的字段：登录密码状态、TTS 密钥、端口转发、用户称谓、
// 群聊上限、TLS 证书目录。
func sampleConfig() map[string]any {
	return map[string]any{
		"has_password":            true,
		"password_auto_generated": false,
		"default_agent":           "claude",
		"user":                    map[string]any{"nickname": "泷泽", "profile": "后台", "extra_nested": map[string]any{"keep": true}},
		"tts":                     map[string]any{"engine": "openai", "openai_api_key": "sk-tts-secret"},
		"port_forward":            map[string]any{"enabled": true, "port": 20001, "transport": "h2"},
		"tls":                     map[string]any{"cert_dir": "/tmp/certs", "active": false},
		"chat":                    map[string]any{"group_max_speeches": 100},
		"mcp": map[string]any{
			"servers": []any{
				map[string]any{
					"name":      "fs",
					"transport": "stdio",
					"command":   "npx",
					"args":      []any{"-y", "@modelcontextprotocol/server-filesystem"},
					"env":       map[string]any{"FS_TOKEN": "real-secret-12345678", "EMPTY": ""},
				},
				map[string]any{
					"name":      "remote",
					"transport": "http",
					"url":       "https://mcp.example.com/mcp",
					"headers":   map[string]any{"Authorization": "Bearer real-bearer-abcdef"},
				},
			},
		},
	}
}

func TestListMCPServersMasksSecrets(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)
	out, res := callConfigTool(t, env.gw, "list_mcp_servers", nil)
	require.False(t, res.IsError)

	body, err := json.Marshal(out)
	require.NoError(t, err)
	raw := string(body)

	require.Contains(t, raw, `"fs"`)
	require.Contains(t, raw, `"remote"`)
	// 密钥绝不能出现，连尾巴以外的部分也不行。
	require.NotContains(t, raw, "real-secret-12345678")
	require.NotContains(t, raw, "real-bearer-abcdef")
	// 占位串在 JSON 里会被 < > 转义（`<redacted>` 变成 \u003credacted\u003e），
	// 所以只验关键字与保留的尾巴。
	require.Contains(t, raw, "u003credacted")
	require.Contains(t, raw, "5678")

	servers := out["servers"].([]any)
	require.Len(t, servers, 2)
	first := servers[0].(map[string]any)
	envMap := first["env"].(map[string]any)
	require.True(t, isMasked(envMap["FS_TOKEN"].(string)))
	require.Equal(t, "", envMap["EMPTY"], "空值表示未配置，保持空")
	require.EqualValues(t, 2, out["count"])
}

// TestUpdateMCPServersPreservesOtherConfig 是本组工具的核心保障：
//
//	GET 完整配置 → 只把 mcp.servers 换成新列表 → PATCH。
//
// 断言方式：假主进程把 PATCH 请求体原样记录，并且用「整份覆盖」的方式保存。
// 因此只要请求体里少了任何一个字段，下面逐字段的 DeepEqual 就必然失败。
func TestUpdateMCPServersPreservesOtherConfig(t *testing.T) {
	original := sampleConfig()
	env := newConfigToolEnv(t, original, nil)

	out, res := callConfigTool(t, env.gw, "update_mcp_servers", map[string]any{
		"servers": []any{
			// 只留 remote，并把 fs 删掉、加一个新的 stdio —— 证明「整体替换」生效，
			// 同时请求体里其余配置必须原样在。
			map[string]any{
				"name":      "remote",
				"transport": "http",
				"url":       "https://mcp.example.com/mcp",
			},
			map[string]any{
				"name":      "git",
				"transport": "stdio",
				"command":   "uvx",
				"args":      []any{"mcp-server-git"},
			},
		},
	})
	require.False(t, res.IsError)

	env.mu.Lock()
	defer env.mu.Unlock()
	require.Len(t, env.patched, 1, "只能发一次 PATCH")

	sent := env.patched[0]

	// 1) mcp.servers 被整份替换：fs 没了，git 出现了。
	sentMCP := sent["mcp"].(map[string]any)
	sentServers := sentMCP["servers"].([]any)
	names := make([]string, 0, len(sentServers))
	for _, s := range sentServers {
		names = append(names, s.(map[string]any)["name"].(string))
	}
	require.ElementsMatch(t, []string{"remote", "git"}, names, "未包含的 fs 必须被删除")

	// 2) 其余每个字段逐一与原始配置比对——一个都不能少、也不能变。
	// 走一遍 JSON 往返再比：请求体经过 HTTP 编解码后，整数会变成 float64、
	// 嵌套对象是 map[string]any，类型与原始值不完全一致，值是同一份。
	sentNormalized := jsonRoundTrip(t, sent)
	for key, want := range jsonRoundTrip(t, original) {
		if key == "mcp" {
			continue
		}
		got, ok := sentNormalized[key]
		require.True(t, ok, "PATCH 请求体丢失了顶层字段 %q —— 这就是把别的配置清空了", key)
		require.Equal(t, want, got, "顶层字段 %q 被改动了", key)
	}

	// 3) 顶层键集合必须完全一致（防止多塞东西，也覆盖上面的循环漏判）。
	require.ElementsMatch(t, keysOf(original), keysOf(sent))

	// 4) mcp 段里除 servers 外的其他键（将来若有）也要保留。
	for k, want := range original["mcp"].(map[string]any) {
		if k == "servers" {
			continue
		}
		require.Equal(t, want, sentMCP[k], "mcp.%s 被改动了", k)
	}

	// 5) 未给 headers 的 remote 条目：旧密钥原样保留（不会被清成空）。
	remote := sentServers[0].(map[string]any)
	require.Equal(t, names[0], "remote")
	require.Equal(t,
		original["mcp"].(map[string]any)["servers"].([]any)[1].(map[string]any)["headers"],
		remote["headers"], "省略 headers 应沿用旧值")

	// 6) 返回值同样打码。
	retBody, err := json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(retBody), "real-bearer-abcdef")
}

// TestUpdateMCPServersRestoresMaskedSecret 验证「读到的打码值原样传回」时，
// 真正写进配置的是旧的真实密钥，而不是 <redacted>。
func TestUpdateMCPServersRestoresMaskedSecret(t *testing.T) {
	original := sampleConfig()
	env := newConfigToolEnv(t, original, nil)

	// 模拟模型：先 list，再把原样列表（含打码值）改一个字段后写回。
	listed, res := callConfigTool(t, env.gw, "list_mcp_servers", nil)
	require.False(t, res.IsError)
	servers := listed["servers"].([]any)
	fs := servers[0].(map[string]any)
	fs["args"] = []any{"-y", "@modelcontextprotocol/server-filesystem", "/data"} // 改非密钥字段

	_, res = callConfigTool(t, env.gw, "update_mcp_servers", map[string]any{"servers": servers})
	require.False(t, res.IsError)

	env.mu.Lock()
	sentServers := env.patched[0]["mcp"].(map[string]any)["servers"].([]any)
	fsSent := sentServers[0].(map[string]any)
	require.Equal(t,
		map[string]any{"FS_TOKEN": "real-secret-12345678", "EMPTY": ""},
		fsSent["env"], "打码值必须还原成旧真实值")
	remoteSent := sentServers[1].(map[string]any)
	require.Equal(t, map[string]any{"Authorization": "Bearer real-bearer-abcdef"}, remoteSent["headers"])
	env.mu.Unlock()
	// 返回给模型的仍是打码值。
	retBody, _ := json.Marshal(mustListAgain(t, env.gw))
	require.NotContains(t, string(retBody), "real-secret-12345678")
}

func mustListAgain(t *testing.T, gw *Gateway) map[string]any {
	t.Helper()
	out, res := callConfigTool(t, gw, "list_mcp_servers", nil)
	require.False(t, res.IsError)
	return out
}

// TestUpdateMCPServersFailsBeforeWriteOnGetError 保证读配置失败时一个字节都不写。
func TestUpdateMCPServersFailsBeforeWriteOnGetError(t *testing.T) {
	dir := t.TempDir()
	var patches int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			patches++
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok-config"))
	gw := NewGateway(srv.URL, dir)

	_, res := callConfigTool(t, gw, "update_mcp_servers", map[string]any{
		"servers": []any{map[string]any{"name": "x", "transport": "stdio", "command": "true"}},
	})
	require.True(t, res.IsError)
	require.Zero(t, patches, "GET 失败时绝不能发 PATCH")
}

// ── 智能体策略 ───────────────────────────────────────────────────

func sampleAgents() []map[string]any {
	return []map[string]any{
		{"id": "claude", "name": "Claude", "backend": "claude", "mcpServers": map[string]any{"mode": "all", "names": []any{}}},
		{"id": "builtin", "name": "内置", "backend": "builtin", "mcpServers": map[string]any{"mode": "none"}},
	}
}

func TestGetAgentMCPPolicyResolvesAllowed(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())

	out, res := callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "claude"})
	require.False(t, res.IsError)
	require.Equal(t, "all", out["policy"].(map[string]any)["mode"])
	require.ElementsMatch(t, []any{"fs", "remote"}, out["allowed_servers"])
	require.Equal(t, "supported", out["backend_mcp_support"])

	out, res = callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "builtin"})
	require.False(t, res.IsError)
	require.Empty(t, out["allowed_servers"])
	require.Equal(t, "unsupported", out["backend_mcp_support"])
}

func TestGetAgentMCPPolicyUnknownAgent(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())
	_, res := callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "nope"})
	require.True(t, res.IsError)
	body, _ := json.Marshal(res.Content)
	require.Contains(t, string(body), "找不到智能体")
	require.Contains(t, string(body), "list_agents")
}

func TestUpdateAgentMCPPolicySelected(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())

	out, res := callConfigTool(t, env.gw, "update_agent_mcp_policy", map[string]any{
		"agent_id": "claude",
		"policy":   map[string]any{"mode": "selected", "names": []any{"remote", "remote"}},
	})
	require.False(t, res.IsError)
	require.Equal(t, []any{"remote"}, out["allowed_servers"])

	env.mu.Lock()
	defer env.mu.Unlock()
	require.Len(t, env.agentPat, 1)
	require.Equal(t, "claude", env.agentPat[0]["id"])
	policy := env.agentPat[0]["mcp_servers"].(map[string]any)
	require.Equal(t, "selected", policy["mode"])
	require.Equal(t, []any{"remote"}, policy["names"], "names 须去重")
}

func TestUpdateAgentMCPPolicyRejectsUnknownName(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())

	_, res := callConfigTool(t, env.gw, "update_agent_mcp_policy", map[string]any{
		"agent_id": "claude",
		"policy":   map[string]any{"mode": "selected", "names": []any{"ghost"}},
	})
	require.True(t, res.IsError, "引用不存在的服务必须在本地拒绝")
	env.mu.Lock()
	defer env.mu.Unlock()
	require.Empty(t, env.agentPat, "校验失败不能发 PATCH")
}

func TestUpdateAgentMCPPolicyRejectsBadMode(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())
	_, res := callConfigTool(t, env.gw, "update_agent_mcp_policy", map[string]any{
		"agent_id": "claude",
		"policy":   map[string]any{"mode": "everything"},
	})
	require.True(t, res.IsError)
	require.Empty(t, env.agentPat)
}

// TestConfigToolsExposeNoGenericConfigTool 守住设计边界：不允许出现
// get_config / update_config 这类通用工具。
func TestConfigToolsExposeNoGenericConfigTool(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())
	session := connectConfigTools(t, env.gw)

	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	forbidden := map[string]bool{"get_config": true, "update_config": true, "config": true, "patch_config": true}
	for _, tool := range tools.Tools {
		require.False(t, forbidden[tool.Name], "不允许暴露通用配置工具 %q", tool.Name)
	}
}

// jsonRoundTrip 把任意值编码成 JSON 再解成 map[string]any，消除 Go 静态类型
// （int vs float64）与被测代码自己构造的嵌套 map 之间的差异。
func jsonRoundTrip(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
