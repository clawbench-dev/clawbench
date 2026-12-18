package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// configToolEnv 起一个假主进程，同时提供 GET /api/config、PATCH /api/config、
// GET /api/agents、PATCH /api/agents，并记录每个请求体供断言。
type configToolEnv struct {
	gw *Gateway

	mu     sync.Mutex
	config map[string]any // 当前「已保存」的完整配置
	agents []map[string]any
	// apps 是 GET /api/apps 的响应体；nil 时该路径 404（既有用例不关心它）。
	apps     []map[string]any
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
			// 跑真实的白名单校验：任何一个 key 不在 PatchableConfigPaths（或其子路径）
			// 里，主进程都会整体 400 forbidden_field。假主进程不跑这一步，整份回写
			// （带着 version / has_password 这类只读字段）在测试里就是假绿的。
			if bad := firstForbiddenPatchPath(body, ""); bad != "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":   "forbidden_field",
					"message": "field '" + bad + "' is not allowed",
				})
				return
			}
			// 通过校验后按键合并，模拟 MergePatchIntoRaw：未出现的键保持原值。
			mergeConfigPatch(env.config, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"needs_restart": false})
		case r.URL.Path == "/api/agents" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"agents": env.agents})
		case r.URL.Path == "/api/apps" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"apps": env.apps})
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
	env.gw = NewGateway(srv.URL, dir, "")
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

// ── 假主进程的 PATCH 白名单 ─────────────────────────────────────────
//
// mcpserver 不能 import internal/handler（会成环），所以这里复刻一份 PATCH 白名单。
// 只需覆盖真实工具会碰到的那些键；其余键一律视为禁止——这正是 GET 视图对象里
// version / has_password / tls.active 这类只读字段的处境。TestFakePatchWhitelistMatchesHandler
// 负责钉住这份复刻与 handler 的真实表不漂移。

// fakePatchablePaths 是 PATCH /api/config 实际接受的叶子路径。
var fakePatchablePaths = map[string]bool{
	"mcp.servers":             true,
	"user.nickname":           true,
	"user.profile":            true,
	"default_agent":           true,
	"chat.group_max_speeches": true,
	"port_forward.port":       true,
	"skills.dirs":             true,
	"skills.repos":            true,
}

// firstForbiddenPatchPath 按 validatePatchFields 的语义找出第一个非法路径：
// 叶子必须是白名单路径；对象只有在下面还有白名单路径时才合法。
func firstForbiddenPatchPath(patch map[string]any, prefix string) string {
	for key, value := range patch {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		if nested, ok := value.(map[string]any); ok {
			if fakePatchablePaths[path] {
				return path // 叶子收到了对象，主进程同样 400
			}
			if !fakeHasPatchableDescendant(path) {
				return path
			}
			if bad := firstForbiddenPatchPath(nested, path); bad != "" {
				return bad
			}
			continue
		}
		if !fakePatchablePaths[path] {
			return path
		}
	}
	return ""
}

func fakeHasPatchableDescendant(path string) bool {
	prefix := path + "."
	for p := range fakePatchablePaths {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// mergeConfigPatch 按键合并，模拟 MergePatchIntoRaw（只处理到本工具用到的深度）。
func mergeConfigPatch(dst, patch map[string]any) {
	for k, v := range patch {
		if nested, ok := v.(map[string]any); ok {
			cur, _ := dst[k].(map[string]any)
			if cur == nil {
				cur = map[string]any{}
			}
			mergeConfigPatch(cur, nested)
			dst[k] = cur
			continue
		}
		dst[k] = v
	}
}

// sampleConfig 是一份完整的 GET /api/config 快照。除了 mcp.servers，它还带着
// 一堆「模型绝不能碰」的字段：登录密码状态、TTS 密钥、端口转发、用户称谓、
// 群聊上限、TLS 证书目录、以及 version（GET 视图里的只读派生字段，PATCH 必拒）。
// TestFakePatchWhitelistMatchesHandler 钉住假主进程复刻的白名单与 handler 真实表一致，
// 避免假主进程悄悄放过某个键、让 update_mcp_servers 的测试再次假绿。
//
// 不能 import internal/handler（会成环：handler 引 mcpserver 的构造，mcpserver 再引
// handler）。所以直接读 settings.go 里 PatchableConfigPaths 的源码文本做比对。
func TestFakePatchWhitelistMatchesHandler(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "handler", "settings.go"))
	require.NoError(t, err)
	text := string(src)

	for p := range fakePatchablePaths {
		require.Contains(t, text, `"`+p+`":`, "假白名单里的 %q 在 handler 白名单中找不到", p)
	}
	// 负例：GET 视图里的只读字段必须两边都拒（tls.active 是派生状态，
	// appearance.local.items / appearance.bing.file 也不在 PATCH 白名单）。
	for _, p := range []string{"version", "has_password", "tls.active", "appearance.local.items", "appearance.bing.file"} {
		require.NotContains(t, text, `"`+p+`":`, "handler 白名单不该含只读字段 %q", p)
		require.Equal(t, p, firstForbiddenPatchPath(map[string]any{p: "x"}, ""), "假白名单必须拒绝 %q", p)
	}
}

func sampleConfig() map[string]any {
	return map[string]any{
		"version":                 "9.9.9", // GET 视图里的只读派生字段，不在 PATCH 白名单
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

// TestUpdateMCPServersOnlySendsMCP 是本组工具的核心保障：
//
//	PATCH 请求体只含 mcp 段，绝不带其他配置。
//
// 假主进程会跑真实的白名单校验：GET 视图里的 version / has_password / tls 等只读字段
// 一旦出现在请求体里就 400。所以下面第一层断言（isError==false）就证明了「没有整份回写」，
// 第二层再逐一确认请求体里除 mcp 外一个键都没有。
func TestUpdateMCPServersOnlySendsMCP(t *testing.T) {
	original := sampleConfig()
	env := newConfigToolEnv(t, original, nil)

	out, res := callConfigTool(t, env.gw, "update_mcp_servers", map[string]any{
		"servers": []any{
			// 只留 remote，并把 fs 删掉、加一个新的 stdio —— 证明「整体替换」生效。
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
	require.False(t, res.IsError, "PATCH 不得因只读字段被拒：%v", res.Content)

	env.mu.Lock()
	defer env.mu.Unlock()
	require.Len(t, env.patched, 1, "只能发一次 PATCH")

	sent := env.patched[0]
	// 1) 请求体只有 mcp 一个顶层键——version / has_password / tls / user 等一概不出现。
	require.Equal(t, []string{"mcp"}, keysOf(sent), "PATCH 请求体必须只有 mcp 段")
	require.NotContains(t, sent, "version")
	require.NotContains(t, sent, "has_password")
	require.NotContains(t, sent, "tls")
	require.NotContains(t, sent, "port_forward")

	// 2) mcp.servers 被整份替换：fs 没了，git 出现了。
	sentMCP := sent["mcp"].(map[string]any)
	require.Equal(t, []string{"servers"}, keysOf(sentMCP), "mcp 段也必须只有 servers")
	sentServers := sentMCP["servers"].([]any)
	names := make([]string, 0, len(sentServers))
	for _, s := range sentServers {
		names = append(names, s.(map[string]any)["name"].(string))
	}
	require.ElementsMatch(t, []string{"remote", "git"}, names, "未包含的 fs 必须被删除")

	// 3) 服务端按键合并后，其余配置原样还在（证明「不传=不动」）。
	for _, key := range []string{"version", "has_password", "tls", "port_forward", "user"} {
		require.Equal(t, original[key], env.config[key], "假主进程合并后 %q 应保持不变", key)
	}

	// 5) 返回值同样打码，且带上差量。
	retBody, err := json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(retBody), "real-bearer-abcdef")
	require.ElementsMatch(t, []any{"git"}, out["added"])
	require.ElementsMatch(t, []any{"fs"}, out["removed"])
	// remote 的内容（transport / url）没变：模型没写 headers，写入补回的旧密钥与原值相同，
	// 因此它不算「改过」。真正的「省略即保留」由 TestUpdateMCPServersOmittingHeadersKeepsOldSecret 覆盖。
	require.Empty(t, asSlice(out["changed"]))
}

// asSlice 把 JSON 解出的数组（可能是 nil = null）规整成 []any，便于 ElementsMatch/Equal。
func asSlice(v any) []any {
	if v == nil {
		return nil
	}
	return v.([]any)
}

// TestUpdateMCPServersOmittingHeadersKeepsOldSecret 验证：模型省略某个条目的
// headers / env 时，写入前会补回旧值，不会把已有密钥清空。
func TestUpdateMCPServersOmittingHeadersKeepsOldSecret(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), nil)

	// remote 只给 transport / url，不带 headers；fs 不带 env。
	_, res := callConfigTool(t, env.gw, "update_mcp_servers", map[string]any{
		"servers": []any{
			map[string]any{"name": "remote", "transport": "http", "url": "https://mcp.example.com/mcp"},
			map[string]any{"name": "fs", "transport": "stdio", "command": "npx"},
		},
	})
	require.False(t, res.IsError)

	env.mu.Lock()
	defer env.mu.Unlock()
	sentServers := env.patched[0]["mcp"].(map[string]any)["servers"].([]any)
	require.Equal(t,
		map[string]any{"Authorization": "Bearer real-bearer-abcdef"},
		sentServers[0].(map[string]any)["headers"], "省略 headers 必须补回旧密钥")
	require.Equal(t,
		map[string]any{"FS_TOKEN": "real-secret-12345678", "EMPTY": ""},
		sentServers[1].(map[string]any)["env"], "省略 env 必须补回旧值")
}

// TestUpdateMCPServersPatchErrorSaysUnchanged 确认 PATCH 失败时错误里明说「配置未变更」。
func TestUpdateMCPServersPatchErrorSaysUnchanged(t *testing.T) {
	// GET 正常返回（旧列表为空），PATCH 一律 400 —— 模拟白名单拒绝。
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"forbidden_field","message":"field 'mcp.servers[0].url' is not allowed"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"mcp": map[string]any{"servers": []any{}}})
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, WriteTokenFile(dir, srv.URL, "tok-config"))
	gw := NewGateway(srv.URL, dir, "")

	_, res := callConfigTool(t, gw, "update_mcp_servers", map[string]any{
		"servers": []any{map[string]any{"name": "x", "transport": "stdio", "command": "true"}},
	})
	require.True(t, res.IsError)
	body, _ := json.Marshal(res.Content)
	require.Contains(t, string(body), "配置未变更")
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
	gw := NewGateway(srv.URL, dir, "")

	_, res := callConfigTool(t, gw, "update_mcp_servers", map[string]any{
		"servers": []any{map[string]any{"name": "x", "transport": "stdio", "command": "true"}},
	})
	require.True(t, res.IsError)
	require.Zero(t, patches, "GET 失败时绝不能发 PATCH")
}

// ── 智能体策略 ───────────────────────────────────────────────────

func sampleAgents() []map[string]any {
	return []map[string]any{
		// 一张勾选清单：没写任何名单 = 按默认表（用户配的服务 + 内置服务都勾上）。
		{"id": "claude", "name": "Claude", "backend": "claude", "mcpServers": map[string]any{}},
		{"id": "builtin", "name": "内置", "backend": "builtin", "mcpServers": map[string]any{"unpicked": []any{"fs", "remote"}}},
	}
}

func TestGetAgentMCPPolicyResolvesAllowed(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())

	out, res := callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "claude"})
	require.False(t, res.IsError)
	// 内置 clawbench 默认开启，所以也算进实际可用的服务名里。
	require.ElementsMatch(t, []any{"fs", "remote", "clawbench"}, out["allowed_servers"])
	require.Equal(t, "supported", out["backend_mcp_support"])

	out, res = callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "builtin"})
	require.False(t, res.IsError)
	require.Empty(t, out["allowed_servers"])
	require.Equal(t, "unsupported", out["backend_mcp_support"])
}

// 用户取消了内置服务 → allowed_servers 里不该再有它。
func TestGetAgentMCPPolicyBuiltinUnpicked(t *testing.T) {
	agents := sampleAgents()
	agents[0]["mcpServers"] = map[string]any{"unpicked": []any{"clawbench"}}
	env := newConfigToolEnv(t, sampleConfig(), agents)

	out, res := callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "claude"})
	require.False(t, res.IsError)
	require.ElementsMatch(t, []any{"fs", "remote"}, out["allowed_servers"])
	require.Equal(t, []any{"clawbench"}, out["policy"].(map[string]any)["unpicked"])
}

// 应用自带的智能体不再是特例：它也默认含内置服务，跟普通智能体一样。
func TestGetAgentMCPPolicyAppAgentHasBuiltinToo(t *testing.T) {
	agents := sampleAgents()
	agents[0]["sourceApp"] = "todo-app"
	env := newConfigToolEnv(t, sampleConfig(), agents)

	out, res := callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "claude"})
	require.False(t, res.IsError)
	require.ElementsMatch(t, []any{"fs", "remote", "clawbench"}, out["allowed_servers"])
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
		"policy":   map[string]any{"picked": []any{"remote", "remote"}, "unpicked": []any{"fs"}},
	})
	require.False(t, res.IsError)
	require.ElementsMatch(t, []any{"remote", "clawbench"}, out["allowed_servers"])

	env.mu.Lock()
	defer env.mu.Unlock()
	require.Len(t, env.agentPat, 1)
	require.Equal(t, "claude", env.agentPat[0]["id"])
	policy := env.agentPat[0]["mcp_servers"].(map[string]any)
	require.Equal(t, []any{"remote"}, policy["picked"], "picked 须去重")
	require.Equal(t, []any{"fs"}, policy["unpicked"])
}

// 模型改清单时必须把取消的名单原样带回去，否则会顺手把用户取消掉的服务又打开。
func TestUpdateAgentMCPPolicyPreservesUnpicked(t *testing.T) {
	agents := sampleAgents()
	agents[0]["mcpServers"] = map[string]any{"unpicked": []any{"clawbench"}}
	env := newConfigToolEnv(t, sampleConfig(), agents)

	out, res := callConfigTool(t, env.gw, "update_agent_mcp_policy", map[string]any{
		"agent_id": "claude",
		"policy":   map[string]any{"picked": []any{"remote"}, "unpicked": []any{"clawbench"}},
	})
	require.False(t, res.IsError)
	require.ElementsMatch(t, []any{"fs", "remote"}, out["allowed_servers"], "取消了内置服务就不该再列出来")

	env.mu.Lock()
	defer env.mu.Unlock()
	policy := env.agentPat[0]["mcp_servers"].(map[string]any)
	require.Equal(t, []any{"clawbench"}, policy["unpicked"])
}

func TestUpdateAgentMCPPolicyRejectsUnknownName(t *testing.T) {
	env := newConfigToolEnv(t, sampleConfig(), sampleAgents())

	_, res := callConfigTool(t, env.gw, "update_agent_mcp_policy", map[string]any{
		"agent_id": "claude",
		"policy":   map[string]any{"picked": []any{"ghost"}},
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

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestGetAgentMCPPolicyCountsAppServers pins that an app-provided server shows
// up in allowed_servers for the agent that can actually reach it.
//
// Without it the tool told the model "this agent has no todo server" while the
// agent was in fact attached to one — and the model then answered the user from
// that wrong list.
func TestGetAgentMCPPolicyCountsAppServers(t *testing.T) {
	agents := sampleAgents()
	agents[0]["sourceApp"] = "todo-app"
	env := newConfigToolEnv(t, sampleConfig(), agents)
	// The fake host serves the app list the tool reads.
	env.apps = []map[string]any{{
		"id":     "todo-app",
		"name":   "Todo",
		"mcp":    []map[string]any{{"name": "todo", "transport": "stdio"}},
		"agents": []map[string]any{{"id": "helper"}},
	}}

	out, res := callConfigTool(t, env.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "claude"})
	require.False(t, res.IsError)
	require.ElementsMatch(t, []any{"fs", "remote", "clawbench", "todo"}, out["allowed_servers"])

	// Another agent (no sourceApp) does not get a scoped app's servers: they
	// belong to that app's agents only.
	agents[1]["sourceApp"] = ""
	env2 := newConfigToolEnv(t, sampleConfig(), sampleAgents())
	env2.apps = env.apps
	out2, res2 := callConfigTool(t, env2.gw, "get_agent_mcp_policy", map[string]any{"agent_id": "claude"})
	require.False(t, res2.IsError)
	require.ElementsMatch(t, []any{"fs", "remote", "clawbench"}, out2["allowed_servers"],
		"a plain agent must not see an app-scoped server")
}

// TestMCPPolicyToChecklistExpandsLegacyModes 钉住老格式（mode / names /
// builtinDisabled）换算成勾选清单的规则：老智能体行里没有 picked/unpicked，
// 不换算就会让 get_agent_mcp_policy 报出与主进程相反的可用清单。
func TestMCPPolicyToChecklistExpandsLegacyModes(t *testing.T) {
	known := []string{"fs", "remote", BuiltinServerName}

	t.Run("all：全部勾上", func(t *testing.T) {
		got := mcpPolicy{Mode: "all"}.toChecklist(known)
		require.ElementsMatch(t, known, got.Picked)
		require.Empty(t, got.Unpicked)
	})

	t.Run("none：全部取消", func(t *testing.T) {
		got := mcpPolicy{Mode: "none"}.toChecklist(known)
		require.Empty(t, got.Picked)
		require.ElementsMatch(t, known, got.Unpicked)
	})

	t.Run("selected：只勾名单里的 + 内置（除非显式关掉）", func(t *testing.T) {
		got := mcpPolicy{Mode: "selected", Names: []string{"remote"}}.toChecklist(known)
		require.ElementsMatch(t, []string{"remote", BuiltinServerName}, got.Picked)
		require.ElementsMatch(t, []string{"fs"}, got.Unpicked)
	})

	t.Run("selected + builtinDisabled：内置也不勾", func(t *testing.T) {
		got := mcpPolicy{Mode: "selected", Names: []string{"remote"}, BuiltinDisabled: true}.toChecklist(known)
		require.ElementsMatch(t, []string{"remote"}, got.Picked)
		require.ElementsMatch(t, []string{"fs", BuiltinServerName}, got.Unpicked)
	})

	t.Run("all + builtinDisabled：只关内置", func(t *testing.T) {
		got := mcpPolicy{Mode: "all", BuiltinDisabled: true}.toChecklist(known)
		require.ElementsMatch(t, []string{"fs", "remote"}, got.Picked)
		require.ElementsMatch(t, []string{BuiltinServerName}, got.Unpicked)
	})

	t.Run("清单形态原样保留（只去重去空白）", func(t *testing.T) {
		got := mcpPolicy{Picked: []string{" fs ", "fs"}, Unpicked: []string{"remote", " "}}.toChecklist(known)
		require.Equal(t, []string{"fs"}, got.Picked)
		require.Equal(t, []string{"remote"}, got.Unpicked)
	})

	t.Run("老格式里 names 出现但 known 里没有的名字也参与换算", func(t *testing.T) {
		// 老行可能记着当时存在、现在已删掉的服务名：换算不能把它悄悄变成「取消」。
		got := mcpPolicy{Mode: "selected", Names: []string{"gone"}}.toChecklist([]string{"fs"})
		require.ElementsMatch(t, []string{"gone"}, got.Picked)
		require.ElementsMatch(t, []string{"fs"}, got.Unpicked)
	})
}

// TestLegacyPickedRules 直接钉 legacyPicked 的判定（与主进程 ServerPicked 同口径）。
func TestLegacyPickedRules(t *testing.T) {
	require.False(t, legacyPicked(mcpPolicy{Mode: "none"}, "fs"))
	require.False(t, legacyPicked(mcpPolicy{Mode: "selected", Names: []string{"fs"}}, "remote"))
	require.True(t, legacyPicked(mcpPolicy{Mode: "selected", Names: []string{"fs"}}, "fs"))
	require.True(t, legacyPicked(mcpPolicy{Mode: "selected"}, BuiltinServerName))
	require.False(t, legacyPicked(mcpPolicy{Mode: "selected", BuiltinDisabled: true}, BuiltinServerName))
	require.False(t, legacyPicked(mcpPolicy{Mode: "all", BuiltinDisabled: true}, BuiltinServerName))
	require.True(t, legacyPicked(mcpPolicy{Mode: "all"}, "fs"))
	require.True(t, legacyPicked(mcpPolicy{Mode: ""}, "fs"), "空 mode 按 all 处理")
	require.True(t, legacyPicked(mcpPolicy{Mode: "everything"}, "fs"), "未知 mode 按 all 处理")
}
