package mcpserver

import (
	"sort"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// withTempRegistry 用临时注册表替换全局注册表，结束后恢复。
//
// 目录缓存（catalogOnce 等）是进程级的，替换注册表时必须一并冲掉，
// 否则后面的测试会看到临时注册表算出来的目录。
func withTempRegistry(t *testing.T, fns ...RegisterFunc) {
	t.Helper()
	origRegistry, origDefs, origCatalog, origReadOnly := registry, catalogDefs, catalog, readOnlyNames
	t.Cleanup(func() {
		registry, catalogDefs, catalog, readOnlyNames = origRegistry, origDefs, origCatalog, origReadOnly
		// 恢复后必须把 Once 也重置成「未执行」，否则后续 collectAll 看到的是
		// 临时注册表算出的「已执行」状态，拿到的是错的目录。
		catalogOnce, catalogEntryOnce = sync.Once{}, sync.Once{}
	})
	resetCaches()
	registry = fns
}

func TestRegisterAndRegisterAll(t *testing.T) {
	var order []string
	withTempRegistry(
		t,
		func(srv *mcp.Server, _ *Gateway) {
			require.NotNil(t, srv)
			order = append(order, "a")
		},
		func(_ *mcp.Server, _ *Gateway) { order = append(order, "b") },
	)

	require.Len(t, allRegistrations(), 2)

	// allRegistrations 返回副本：改动返回值不能影响注册表。
	got := allRegistrations()
	got[0] = nil
	require.NotNil(t, allRegistrations()[0])

	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	registerAll(srv, &Gateway{}, nil)
	require.Equal(t, []string{"a", "b"}, order, "注册函数须按注册顺序执行")
}

// 目录里每个工具都必须有元数据，元数据里也不能有根本不存在的工具。
func TestCatalogMatchesRegisteredTools(t *testing.T) {
	defs := collectAll()
	registered := make([]string, 0, len(defs))
	for _, d := range defs {
		registered = append(registered, d.tool.Name)
	}
	sort.Strings(registered)

	names := toolNames()
	sort.Strings(names)
	require.Equal(t, registered, names, "Catalog 与真实注册的工具必须一一对应")

	metas := make([]string, 0, len(toolMetas))
	for name := range toolMetas {
		metas = append(metas, name)
	}
	sort.Strings(metas)
	require.Equal(t, registered, metas, "metas 里不能多出或缺少工具")

	// 业务工具数量固定为 94（41 个原有工具 + 23 个 browser_* + 2 个记忆工具 +
	// 5 个知识库写工具 + 7 个端口映射工具 + 3 个桥接器/映射探测工具 + 1 个 skill_write
	// + 7 个工作流工具 + 4 个待办工具 + 1 个 start_chat；不含已删除的 ping 验证工具、list_skills 与 read_user_guide ——
	// 后者现在是出厂技能）。
	// 端口映射与「设备服务」已合并：网络、服务两层的 5 个工具退场，设备服务
	// 的登记/修改/删除就是建/改/删一条桥接器映射（端口映射那 7 个工具）。
	require.Len(t, registered, 94)
}

func TestCatalogShape(t *testing.T) {
	entries := catalogEntries()
	groups := map[string]bool{}
	for _, g := range Groups() {
		groups[g] = true
	}
	for _, e := range entries {
		require.True(t, groups[e.Group], "%s 的分组 %q 不在固定分组里", e.Name, e.Group)
		require.NotEmpty(t, e.Label)
		require.Greater(t, e.Bytes, 0, "%s 的定义字节数应为正", e.Name)
	}

	// 只读 / 危险的划分按约定。
	require.True(t, isReadOnly("list_tasks"))
	require.True(t, isReadOnly("get_task"))
	require.True(t, isReadOnly("search_conversations"))
	require.True(t, isReadOnly("query_usage"))
	require.True(t, isReadOnly("list_task_executions"))
	require.True(t, isReadOnly("get_forge_binding"))
	// 新加的三个浏览器工具里，两个网络工具是只读；cookies 不是（交出的
	// HttpOnly 会话 Cookie 能顶替登录，与 browser_evaluate 同一口径，「只选只读」
	// 不该把它放出去）。
	for _, name := range []string{"browser_network_requests", "browser_network_request"} {
		require.True(t, isReadOnly(name), "%s 应为只读工具", name)
		require.False(t, toolMetas[name].NeedsConfirm, "%s 只读，不该需要确认", name)
	}
	require.False(t, isReadOnly("browser_cookies"), "browser_cookies 交出的 HttpOnly 会话 Cookie 能顶替登录，不能进只读集合")
	require.False(t, toolMetas["browser_cookies"].NeedsConfirm, "browser_cookies 靠工具开关控制，不走确认闸")
	for _, name := range []string{
		"delete_task", "delete_agent", "update_mcp_servers", "update_agent_mcp_policy", "update_agent",
		"create_kb_collection", "delete_kb_collection", "add_kb_document", "delete_kb_document", "reindex_kb_collection",
	} {
		m := toolMetas[name]
		require.True(t, m.NeedsConfirm, "%s 应为需确认操作", name)
		require.False(t, m.ReadOnly, "%s 不应同时标为只读", name)
	}

	// 默认值：全部启用（禁用名单为空）。
	def := enabledFromDisabled(nil)
	for _, e := range entries {
		require.True(t, def[e.Name], "%s 默认应启用", e.Name)
	}
}

func TestCatalogEnabledFlag(t *testing.T) {
	all := Catalog(nil)
	for _, tool := range all {
		require.True(t, tool.Enabled)
	}
	one := Catalog(map[string]bool{"list_tasks": true})
	for _, tool := range one {
		require.Equal(t, tool.Name == "list_tasks", tool.Enabled)
	}
}

func isReadOnly(name string) bool {
	return toolMetas[name].ReadOnly
}

// 分组是给用户看的分类，一张表把它钉死：一组只装同一件事的工具。
// 新增工具必须在这里也选好组——放到不相关的组里，用户在设置里找工具时就
// 得在几个组之间来回翻（这正是这次重新分组的起因）。
// 组名清单必须与 Groups() 完全一致：多一组空组或少一组都由这条兜住。
func TestCatalogGroupMembership(t *testing.T) {
	want := map[string][]string{
		GroupHistory: {"export_session", "get_message", "list_projects", "search_conversations", "search_sessions"},
		GroupSession: {"start_chat"},
		GroupKB: {
			"add_kb_document", "create_kb_collection", "delete_kb_collection", "delete_kb_document",
			"list_kb_collections", "list_kb_documents", "reindex_kb_collection", "search_knowledge_base",
		},
		GroupUsage: {"query_usage"},
		GroupTodo:  {"add_todo", "delete_todo", "list_todos", "update_todo"},
		GroupWorkflow: {
			"check_workflow", "create_workflow", "delete_workflow",
			"get_workflow", "list_workflows", "start_workflow", "update_workflow",
		},
		GroupTask: {
			"create_task", "delete_task", "get_forge_binding", "get_task",
			"list_task_executions", "list_tasks", "update_task",
		},
		GroupAgent: {
			"create_agent", "deep_self_test_agent", "delete_agent", "get_agent", "list_agents",
			"list_model_providers", "refresh_agent_models", "self_test_agent", "set_default_agent",
			"update_agent",
		},
		GroupSkill:  {"refresh_skills", "skill_write", "update_skill_dirs", "update_skill_repos"},
		GroupMemory: {"memory_list", "memory_write"},
		GroupMCP: {
			"get_agent_mcp_policy", "list_mcp_servers", "list_mcp_tools",
			"update_agent_mcp_policy", "update_mcp_servers", "update_mcp_tools",
		},
		GroupProfile: {"get_user_profile", "update_user_profile"},
		GroupSecret:  {"secret_http", "secret_list", "secret_request", "secret_run"},
		GroupDevice: {
			"list_devices", "scan_device_network", "test_mapping",
		},
		GroupProxy: {
			"add_port_mapping", "delete_port_mapping", "list_port_mappings", "scan_lan_devices",
			"scan_server_ports", "set_port_mapping_enabled", "update_port_mapping",
		},
		GroupBrowser: {
			"browser_back", "browser_click", "browser_clients", "browser_close_tab", "browser_cookies",
			"browser_dialog", "browser_evaluate", "browser_find", "browser_hover", "browser_navigate",
			"browser_network_request", "browser_network_requests", "browser_new_tab", "browser_press",
			"browser_screenshot", "browser_scroll", "browser_select", "browser_snapshot", "browser_tab",
			"browser_tabs", "browser_type", "browser_use_client", "browser_wait",
		},
	}

	got := map[string][]string{}
	for _, e := range catalogEntries() {
		got[e.Group] = append(got[e.Group], e.Name)
	}
	for _, n := range got {
		sort.Strings(n)
	}
	require.Equal(t, want, got, "分组与工具成员必须和约定一致")

	// 约定表的组名必须就是 Groups() 那一串：Groups() 里多出一组而不在表里，
	// 说明有人加了组没加成员；表里有而 Groups() 没有，那一组会落到前端的「其他」。
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, Groups(), keys)
}
