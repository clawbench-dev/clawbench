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
	assert.Equal(t, []string{"run-1"}, wfhistory.WorkflowRunAggregateSessionIDs("run-1"))
}

func TestWorkflowRunAggregateSessionIDsIncludesNodes(t *testing.T) {
	setupDB(t)
	runSid := helperCreateSessionWithType(t, "workflow")
	nodeA := helperCreateSessionWithType(t, "workflow_node")
	nodeB := helperCreateSessionWithType(t, "workflow_node")
	helperCreateWorkflowRunTables(t, runSid, []string{nodeA, nodeB})

	got := wfhistory.WorkflowRunAggregateSessionIDs(runSid)
	assert.Equal(t, []string{runSid, nodeA, nodeB}, got)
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

	_, _, err = wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 0, 0)
	require.Error(t, err)
	_, _, err = wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 10, 0)
	require.Error(t, err)
	_, _, err = wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 10, 99)
	require.Error(t, err)
}
