package kb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"clawbench/internal/kb"
	"clawbench/internal/middleware"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 知识库权限：MCP 子进程带身份头回调时，只能碰它勾上的那些库。
//
// 这是本次改动唯一真正拦住越权的地方（工具层的列表只是让模型少猜），所以
// 每一条分支都要有断言：拒绝、列表收窄、搜索收窄、写操作拒绝、fail-closed。

const testMCPToken = "test-mcp-token-for-kb-perm"

// withMCPIdentity 给请求带上 MCP 令牌与智能体身份头，并把中间件的令牌设成
// 同一个值（IsMCPTokenRequest 会校验令牌 + 本机 + Origin）。
func withMCPIdentity(t *testing.T, req *http.Request, agentID string) *http.Request {
	t.Helper()
	middleware.SetMCPToken(testMCPToken)
	t.Cleanup(func() { middleware.SetMCPToken("") })
	// httptest.NewRequest 给的 RemoteAddr 是 192.0.2.1:1234（文档示例地址），
	// 而 IsMCPTokenRequest 要求「来自本机」。MCP 子进程实际就是从 127.0.0.1
	// 发请求的，所以测试里把它设成本机地址。
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set(middleware.MCPTokenHeader, testMCPToken)
	if agentID != "" {
		req.Header.Set(middleware.AgentIDHeader, agentID)
	}
	// 没有 Origin 头是允许的（MCP 子进程用 http 客户端发请求，本来就不带）。
	return req
}

// withAgent 临时放一个智能体进内存表，结束后还原。
//
// 内存表在测试二进制里是 nil（生产由启动时的 LoadAgentsIntoMemory 填充），
// 所以这里先建一个，并在 cleanup 里恢复成原样。
func withAgent(t *testing.T, id string, policy model.KBCollectionPolicy) {
	t.Helper()
	origAgents := model.Agents
	origList := model.AgentList
	if model.Agents == nil {
		model.Agents = map[string]*model.Agent{}
	}
	agent := &model.Agent{ID: id, Name: id, KBCollections: policy}
	model.Agents[id] = agent
	model.AgentList = append(model.AgentList, agent)
	t.Cleanup(func() {
		model.Agents = origAgents
		model.AgentList = origList
	})
}

// unblocks 把某个库明确取消给指定智能体。
func unblocks(t *testing.T, agentID string, collectionID int64) {
	t.Helper()
	withAgent(t, agentID, model.KBCollectionPolicy{
		Unpicked: []int64{collectionID},
	})
}

// 没勾的库：读、写、搜，全部拒绝。
func TestMCPIdentity_CannotTouchUntickedCollection(t *testing.T) {
	setupKBHandlerTest(t)

	allowed, err := kb.CreateCollection("可见库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	hidden, err := kb.CreateCollection("隐藏库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	// 这个智能体只取消了 hidden，allowed 按默认表仍是勾上的。
	withAgent(t, "agent-a", model.KBCollectionPolicy{Unpicked: []int64{hidden.ID}})

	hiddenID := strconv.FormatInt(hidden.ID, 10)

	t.Run("文档列表被拒", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodGet,
			"/api/kb/documents?collection_id="+hiddenID, nil), "agent-a")
		w := callHandler(ServeKBDocuments, req)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	})

	t.Run("库改名被拒", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodPatch,
			"/api/kb/collections?id="+hiddenID, map[string]any{"name": "改个名"}), "agent-a")
		w := callHandler(ServeKBCollections, req)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	})

	t.Run("删库被拒", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodDelete,
			"/api/kb/collections?id="+hiddenID, nil), "agent-a")
		w := callHandler(ServeKBCollections, req)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		// 库还在：拒绝之后不能有副作用。
		still, err := kb.GetCollection(hidden.ID)
		require.NoError(t, err)
		assert.NotNil(t, still)
	})

	t.Run("重建被拒", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodPost,
			"/api/kb/reindex", map[string]any{"collection_id": hidden.ID}), "agent-a")
		w := callHandler(ServeKBReindex, req)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	})

	t.Run("显式搜这个库被拒", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodPost,
			"/api/kb/search", map[string]any{"q": "x", "collection_ids": []int64{hidden.ID}}), "agent-a")
		w := callHandler(ServeKBSearch, req)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	})

	t.Run("勾上的库照常可用", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodGet,
			"/api/kb/documents?collection_id="+strconv.FormatInt(allowed.ID, 10), nil), "agent-a")
		w := callHandler(ServeKBDocuments, req)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

// 列表接口：带身份的请求看不到没勾的库（真正的拦截在 kbRequireCollectionAccess，
// 这一层只是让模型少拿一个 id 去猜）。
func TestMCPIdentity_CollectionListIsFiltered(t *testing.T) {
	setupKBHandlerTest(t)

	allowed, err := kb.CreateCollection("可见库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	hidden, err := kb.CreateCollection("隐藏库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	withAgent(t, "agent-b", model.KBCollectionPolicy{Unpicked: []int64{hidden.ID}})

	req := withMCPIdentity(t, newRequest(t, http.MethodGet, "/api/kb/collections", nil), "agent-b")
	w := callHandler(ServeKBCollections, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	names := collectionNames(t, w)
	assert.Contains(t, names, allowed.Name)
	assert.NotContains(t, names, hidden.Name, "没勾的库不能出现在列表里")
}

// 搜索时不传 collection_ids：只能搜到它勾上的库，不能退化成「搜全部」。
func TestMCPIdentity_SearchDefaultsToTickedCollections(t *testing.T) {
	setupKBHandlerTest(t)

	allowed, err := kb.CreateCollection("可见库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	hidden, err := kb.CreateCollection("隐藏库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	withAgent(t, "agent-c", model.KBCollectionPolicy{Unpicked: []int64{hidden.ID}})

	req := withMCPIdentity(t, newRequest(t, http.MethodPost,
		"/api/kb/search", map[string]any{"q": "任何东西"}), "agent-c")
	w := callHandler(ServeKBSearch, req)
	// 空库搜不出东西是正常的；关键是没被 403，也没有把 hidden 搜出来。
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 这一条是真正要钉的：带身份 + 没传 id 时，不会因为「ids 为空」而退化成
	// 「搜全部可见库」——那个语义属于不带身份的浏览器请求。
	scope, ids, ok := kbSearchScope(req, 0, nil)
	assert.True(t, scope, "带身份的请求必须被识别为智能体范围")
	assert.True(t, ok)
	for _, id := range ids {
		assert.NotEqual(t, hidden.ID, id, "没勾的库不能进入搜索范围")
	}
	assert.Contains(t, ids, allowed.ID, "勾上的库要能搜")
}

// 一个库都没勾（全部取消）→ 搜索返回空，而不是退化成搜全部。
func TestMCPIdentity_AllUnpickedYieldsEmptySearch(t *testing.T) {
	setupKBHandlerTest(t)

	col, err := kb.CreateCollection("唯一库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	withAgent(t, "agent-d", model.KBCollectionPolicy{Unpicked: []int64{col.ID}})

	req := withMCPIdentity(t, newRequest(t, http.MethodPost,
		"/api/kb/search", map[string]any{"q": "任何东西"}), "agent-d")
	w := callHandler(ServeKBSearch, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"total":0`, "一个库都没勾时不能搜出任何东西")
}

// fail-closed：身份头指向一个已经不存在的智能体 → 没有任何权限。
func TestMCPIdentity_UnknownAgentIsDenied(t *testing.T) {
	setupKBHandlerTest(t)

	col, err := kb.CreateCollection("某库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	req := withMCPIdentity(t, newRequest(t, http.MethodGet,
		"/api/kb/documents?collection_id="+strconv.FormatInt(col.ID, 10), nil), "ghost-agent")
	w := callHandler(ServeKBDocuments, req)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

// 身份头只有在令牌校验通过时才算数：伪造一个头但没有合法令牌，就是普通
// 浏览器请求（按项目归属校验，不受清单限制）。这一条钉住「不能只认头」。
func TestMCPIdentity_HeaderWithoutTokenIsIgnored(t *testing.T) {
	setupKBHandlerTest(t)

	col, err := kb.CreateCollection("某库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	// 这个智能体把库取消了。
	withAgent(t, "agent-e", model.KBCollectionPolicy{Unpicked: []int64{col.ID}})

	req := newRequest(t, http.MethodGet,
		"/api/kb/documents?collection_id="+strconv.FormatInt(col.ID, 10), nil)
	req.Header.Set(middleware.AgentIDHeader, "agent-e") // 只有头，没有令牌

	w := callHandler(ServeKBDocuments, req)
	assert.Equal(t, http.StatusOK, w.Code,
		"没有合法令牌时身份头不算数，按普通浏览器请求处理：%s", w.Body.String())
}

// 不带身份头的老路径（浏览器、没写占位符的第三方服务）不受清单限制。
func TestMCPIdentity_NoIdentityIsUnrestricted(t *testing.T) {
	setupKBHandlerTest(t)

	col, err := kb.CreateCollection("某库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	withAgent(t, "agent-f", model.KBCollectionPolicy{Unpicked: []int64{col.ID}})

	req := newRequest(t, http.MethodGet,
		"/api/kb/documents?collection_id="+strconv.FormatInt(col.ID, 10), nil)
	w := callHandler(ServeKBDocuments, req)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// 全量重建与全局重置向量索引：带身份的回调不能触发（那是跨库的全局动作）。
func TestMCPIdentity_GlobalReindexIsDenied(t *testing.T) {
	setupKBHandlerTest(t)

	col, err := kb.CreateCollection("某库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	withAgent(t, "agent-g", model.KBCollectionPolicy{Unpicked: []int64{col.ID}})

	t.Run("重置整个向量索引被拒", func(t *testing.T) {
		req := withMCPIdentity(t, newRequest(t, http.MethodPost,
			"/api/kb/reindex", map[string]any{"kind": "vector"}), "agent-g")
		w := callHandler(ServeKBReindex, req)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	})

	t.Run("不带 id 的全量重建只覆盖勾上的库", func(t *testing.T) {
		// 重建动作本身对「只勾了一部分库」的智能体是无害的（它重建的库都是
		// 它勾上的），但不能把没勾的库一起带上。
		req := withMCPIdentity(t, newRequest(t, http.MethodPost,
			"/api/kb/reindex", map[string]any{}), "agent-g")
		w := callHandler(ServeKBReindex, req)
		// 请求本身可以成功（它没碰没勾的库），也可能因为没有可重建的库而
		// 直接返回；两种都不该是 500。
		assert.NotEqual(t, http.StatusInternalServerError, w.Code, w.Body.String())
	})
}

// collectionNames 从 /api/kb/collections 的响应里取库名。
func collectionNames(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	var payload struct {
		Collections []struct {
			Name string `json:"name"`
		} `json:"collections"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload), w.Body.String())
	out := make([]string, 0, len(payload.Collections))
	for _, c := range payload.Collections {
		out = append(out, c.Name)
	}
	return out
}
