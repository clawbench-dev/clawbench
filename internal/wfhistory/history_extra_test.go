package wfhistory_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/wfhistory"
)

func TestNodeSessionsAndAggregateWithoutDB(t *testing.T) {
	restore := store.SnapshotDBForTest()
	t.Cleanup(restore)
	store.SetDBForTest(nil, nil)

	assert.Nil(t, wfhistory.NodeSessions(""))
	assert.Nil(t, wfhistory.NodeSessions("s1"))
	assert.False(t, wfhistory.IsWorkflowRunSessionWithHistory(""))
	assert.Nil(t, wfhistory.WorkflowRunAggregateSessionIDs("run-1"))
}

func TestWorkflowRunAggregateSessionIDsIncludesNodes(t *testing.T) {
	setupDB(t)
	runSid := helperCreateSessionWithType(t, "workflow")
	nodeA := helperCreateSessionWithType(t, "workflow_node")
	nodeB := helperCreateSessionWithType(t, "workflow_node")
	helperCreateWorkflowRunTables(t, runSid, []string{nodeA, nodeB})

	got := wfhistory.WorkflowRunAggregateSessionIDs(runSid)
	assert.Equal(t, []string{nodeA, nodeB}, got, "只有节点会话：运行会话是壳，不读它的聊天记录")
	assert.Equal(t, []string{nodeA, nodeB}, wfhistory.NodeSessions(runSid))
	assert.True(t, wfhistory.IsWorkflowRunSessionWithHistory(runSid))
}

func TestGetWorkflowRunHistoryPaged_FilesAndEmptyNodeSession(t *testing.T) {
	setupDB(t)
	runSid := helperCreateSessionWithType(t, "workflow")
	nodeA := helperCreateSessionWithType(t, "workflow_node")
	// 一条没有 session_id 的节点行（被过滤掉），外加一条真正的节点会话。
	helperCreateWorkflowRunTables(t, runSid, []string{"", nodeA})

	files := []model.FileEntry{{Path: "/a/b.go"}}
	_, err := service.AddChatMessage("/project", "workflow", nodeA, "user", "带附件", files, false, "")
	require.NoError(t, err)

	msgs, total, err := wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0].Files, 1)
	assert.Equal(t, "/a/b.go", msgs[0].Files[0].Path)
}

// 数据库关掉之后，各条错误分支都要老老实实返回错误（而不是 panic 或返回半截数据）。
func TestGetWorkflowRunHistoryPaged_QueryErrors(t *testing.T) {
	setupDB(t)
	runSid := helperCreateSessionWithType(t, "workflow")
	// 先把项目路径解析进缓存，关库后 ProjectIDForPath 仍能返回 id。
	_, err := store.ProjectIDForPath("/project")
	require.NoError(t, err)

	store.Close()

	assert.Nil(t, wfhistory.NodeSessions(runSid))
	assert.False(t, wfhistory.IsWorkflowRunSessionWithHistory(runSid))

	// 关库后取不到节点会话：聚合读回空（不报错），而不是 panic 或返回半截数据。
	msgs, total, err := wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, msgs)
	assert.Equal(t, 0, total)
}

// 项目 id 解析失败（库已关）→ 聚合查询直接把错误报出来，不返回半截数据。
func TestGetWorkflowRunHistoryPaged_ProjectIDError(t *testing.T) {
	setupDB(t)
	runSid := helperCreateSessionWithType(t, "workflow")
	nodeA := helperCreateSessionWithType(t, "workflow_node")
	helperCreateWorkflowRunTables(t, runSid, []string{nodeA})
	store.Close()

	msgs, total, err := wfhistory.GetWorkflowRunHistoryPaged("/brand-new-project", runSid, 0, 0)
	require.Error(t, err)
	assert.Empty(t, msgs)
	assert.Equal(t, 0, total)
}

// 节点会话有消息、但读消息本身失败（chat_history 表被删）→ 三条查询路径都
// 把错误报出来（不带 limit / 带 limit / 带游标）。
func TestGetWorkflowRunHistoryPaged_MessageQueryErrors(t *testing.T) {
	for _, tc := range []struct {
		name            string
		limit, beforeID int
	}{
		{"no limit", 0, 0},
		{"first page", 10, 0},
		{"cursor page", 10, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupDB(t)
			runSid := helperCreateSessionWithType(t, "workflow")
			nodeA := helperCreateSessionWithType(t, "workflow_node")
			helperCreateWorkflowRunTables(t, runSid, []string{nodeA})
			// 先把项目 id 解析进缓存，再删 chat_history，让计数与查询都失败。
			_, err := store.ProjectIDForPath("/project")
			require.NoError(t, err)
			_, err = store.WriteExec(`DROP TABLE chat_history`)
			require.NoError(t, err)

			msgs, _, err := wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, tc.limit, tc.beforeID)
			require.Error(t, err)
			assert.Empty(t, msgs)
		})
	}
}
