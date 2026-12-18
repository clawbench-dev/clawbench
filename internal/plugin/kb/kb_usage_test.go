package kb

import (
	"net/http"
	"testing"

	"clawbench/internal/kb"

	"github.com/stretchr/testify/require"
)

// 引用统计的触发点从「自动注入时」改成「搜索命中时」：面板手动搜一次、
// 智能体经 MCP 搜一次，各算一次。同一次搜索里同一文档命中多段只算一次。
func TestServeKBSearch_RecordsDocumentUsage(t *testing.T) {
	env := setupKBHandlerTest(t)
	col, err := kb.CreateCollection("资料", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	indexKBChunks(t, col.ID, "handbook", "报销流程：先提交申请，再等财务审批。报销流程说明。")

	search := func(body map[string]any) {
		req := withProjectCookie(newRequest(t, http.MethodPost, "/api/kb/search", body), env.ProjectDir)
		w := callHandler(ServeKBSearch, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}

	// 面板搜索：没有对话 id，仍然记一次。
	search(map[string]any{"q": "报销流程"})
	usage, err := kb.ListDocumentUsage(col.ID)
	require.NoError(t, err)
	require.Len(t, usage, 1)
	require.Equal(t, 1, usage[0].Count)

	// 智能体搜索：带上对话 id，再记一次。
	search(map[string]any{"q": "报销流程", "session_id": "sess-1"})
	usage, err = kb.ListDocumentUsage(col.ID)
	require.NoError(t, err)
	require.Len(t, usage, 1)
	require.Equal(t, 2, usage[0].Count)

	// 没有命中就不记。
	search(map[string]any{"q": "完全不相关的词"})
	usage, err = kb.ListDocumentUsage(col.ID)
	require.NoError(t, err)
	require.Equal(t, 2, usage[0].Count)

	// 面板逐字输入的防抖搜索传 count_usage:false，不计数——打一个词会触发
	// 好几次搜索，每次都记会让被引用次数虚高。
	search(map[string]any{"q": "报销流程", "count_usage": false})
	usage, err = kb.ListDocumentUsage(col.ID)
	require.NoError(t, err)
	require.Equal(t, 2, usage[0].Count)
}
