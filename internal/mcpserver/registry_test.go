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

	// 业务工具数量固定为 72（41 个原有工具 + 17 个 browser_* + 2 个记忆工具 +
	// 5 个知识库写工具 + 7 个端口映射工具；不含已删除的 ping 验证工具，也不含已删除的
	// list_skills —— 它把每个技能的绝对路径发给任意智能体，使每智能体的技能
	// 白名单形同虚设，见 TestListSkillsToolIsGone；也不含已删除的
	// read_user_guide —— 用户手册现在是出厂技能，AI 从技能表里读）。
	require.Len(t, registered, 72)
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
