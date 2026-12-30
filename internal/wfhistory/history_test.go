package wfhistory_test

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/db"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/wfhistory"
)

// setupDB 起一套生产 schema 的库（用 db.InitDB，避免手抄 DDL 与生产漂移）。
func setupDB(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir = tmpDir
	model.DataDir = filepath.Join(tmpDir, ".clawbench")
	t.Cleanup(func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
	})
	restoreDB := store.SnapshotDBForTest()
	t.Cleanup(restoreDB)
	require.NoError(t, db.InitDB())
	t.Cleanup(store.Close)
}

// 工作流运行会话的历史是**跨会话聚合**的：一次节点执行 = 一条普通会话，它的
// 消息写在节点会话自己身上，运行会话只放跨节点的东西。总览屏读到的必须是两边
// 合起来的、按写入先后排好的那一串。
func TestGetWorkflowRunHistoryPaged_AggregatesNodeSessions(t *testing.T) {
	setupDB(t)

	// 运行会话 + 两条节点会话（同一节点跑了两遍 = 两条会话）。
	runSid := helperCreateSessionWithType(t, "workflow")
	nodeA1 := helperCreateSessionWithType(t, "workflow_node")
	nodeA2 := helperCreateSessionWithType(t, "workflow_node")
	other := helperCreateSessionWithType(t, "chat")
	helperCreateWorkflowRunTables(t, runSid, []string{nodeA1, nodeA2})

	// 交错写入：运行会话系统行 → 节点1 的用户/助手 → 运行会话确认卡 → 节点2。
	_, err := service.AddChatMessage("/project", "workflow", runSid, "system", "第 1 步 · 甲", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "workflow", nodeA1, "user", "开始干活", nil, false, "", nodeA1)
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "workflow", nodeA1, "assistant", "干完了", nil, false, "", nodeA1)
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "workflow", runSid, "assistant", "确认卡", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessageWithAgent("/project", "workflow", nodeA2, "user", "再来一遍", nil, false, "", nodeA2)
	require.NoError(t, err)
	// 别的会话（不在这个运行里）的消息绝不能混进来。
	_, err = service.AddChatMessage("/project", "claude", other, "user", "无关会话", nil, false, "")
	require.NoError(t, err)

	msgs, total, err := wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 0, 0)
	require.NoError(t, err)
	require.Equal(t, 5, total)
	require.Len(t, msgs, 5)
	assert.Equal(t, []string{"第 1 步 · 甲", "开始干活", "干完了", "确认卡", "再来一遍"},
		[]string{msgs[0].Content, msgs[1].Content, msgs[2].Content, msgs[3].Content, msgs[4].Content})

	// 每条消息都带着它自己那条会话的 id（前端据此归属节点）。
	assert.Equal(t, runSid, msgs[0].SessionID)
	assert.Equal(t, nodeA1, msgs[1].SessionID)
	assert.Equal(t, nodeA1, msgs[2].SessionID)
	assert.Equal(t, runSid, msgs[3].SessionID)
	assert.Equal(t, nodeA2, msgs[4].SessionID)

	// 分页游标：id < 游标取最近 2 条。
	page, total, err := wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 2, int(msgs[3].ID))
	require.NoError(t, err)
	require.Equal(t, 5, total)
	require.Len(t, page, 2)
	assert.Equal(t, []string{"开始干活", "干完了"}, []string{page[0].Content, page[1].Content})

	// 首次加载取最新 2 条。
	latest, _, err := wfhistory.GetWorkflowRunHistoryPaged("/project", runSid, 2, 0)
	require.NoError(t, err)
	require.Len(t, latest, 2)
	assert.Equal(t, []string{"确认卡", "再来一遍"}, []string{latest[0].Content, latest[1].Content})
}

// 普通会话不走聚合（只读它自己），免得把无关会话的消息拉进来。
func TestGetWorkflowRunHistoryPaged_OnlyRunSessionsAggregate(t *testing.T) {
	setupDB(t)
	sid := helperCreateSessionWithType(t, "chat")
	_, err := service.AddChatMessage("/project", "claude", sid, "user", "普通消息", nil, false, "")
	require.NoError(t, err)

	assert.False(t, wfhistory.IsWorkflowRunSessionWithHistory(sid))
	msgs, total, err := service.GetChatHistoryPaged("/project", "claude", sid, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Len(t, msgs, 1)
}

var wfHistorySessSeq int

// helperCreateSessionWithType 建一条指定 session_type 的会话。
func helperCreateSessionWithType(t *testing.T, sessionType string) string {
	t.Helper()
	pid, err := store.ProjectIDForPath("/project")
	require.NoError(t, err)
	wfHistorySessSeq++
	sid := "sess-" + sessionType + "-" + strconv.Itoa(wfHistorySessSeq)
	_, err = store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, ?, 'claude', '', ?)`,
		sid, pid, sessionType,
	)
	require.NoError(t, err)
	return sid
}

// helperCreateWorkflowRunTables 登记「这次运行用过的节点会话」（生产表已由
// db.InitDB 建好）。
func helperCreateWorkflowRunTables(t *testing.T, runSessionID string, nodeSessionIDs []string) {
	t.Helper()
	_, err := store.WriteExec(
		`INSERT OR REPLACE INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id)
		 VALUES ('wfr-agg', 'wf-1', '{}', 'succeeded', ?)`,
		runSessionID,
	)
	require.NoError(t, err)
	for i, nsid := range nodeSessionIDs {
		_, err = store.WriteExec(
			`INSERT OR REPLACE INTO workflow_run_nodes (id, run_id, node_id, status, session_id) VALUES (?, 'wfr-agg', 'a', 'succeeded', ?)`,
			"wfn-agg-"+strconv.Itoa(i), nsid,
		)
		require.NoError(t, err)
	}
}

// LastNodeSession 取「最后开始的那次节点执行」的会话：按 workflow_run_nodes
// 自己的执行顺序判（started_at 升序，同秒按插入顺序），不看 chat_history——
// 最后一步刚建了会话就被取消（一条消息都没有）时，按最后一条消息找会退回上一步。
func TestLastNodeSession(t *testing.T) {
	setupDB(t)

	runSid := helperCreateSessionWithType(t, "workflow")
	step1 := helperCreateSessionWithType(t, "workflow_node")
	step2 := helperCreateSessionWithType(t, "workflow_node")

	_, err := store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id)
		 VALUES ('wfr-last', 'wf-1', '{}', 'succeeded', ?)`, runSid)
	require.NoError(t, err)
	// 同一秒里的两步：rowid 在后的那条才是「最后开始」的。
	for i, nsid := range []string{step1, step2} {
		_, err = store.WriteExec(
			`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id, started_at)
			 VALUES (?, 'wfr-last', 'a', 'succeeded', ?, '2026-01-01 10:00:00')`,
			"wfn-last-"+strconv.Itoa(i), nsid)
		require.NoError(t, err)
	}
	assert.Equal(t, step2, wfhistory.LastNodeSession(runSid))

	// 有 started_at 更晚的：以时间为准，不以插入顺序。
	step3 := helperCreateSessionWithType(t, "workflow_node")
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id, started_at)
		 VALUES ('wfn-last-early', 'wfr-last', 'a', 'succeeded', ?, '2026-01-01 09:00:00')`, step3)
	require.NoError(t, err)
	assert.Equal(t, step2, wfhistory.LastNodeSession(runSid), "时间更早的行不能顶掉最后一步")

	// 没有会话 id 的节点行（脚本节点）不算。
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, status, session_id, started_at)
		 VALUES ('wfn-last-script', 'wfr-last', 's', 'succeeded', '', '2026-01-01 11:00:00')`)
	require.NoError(t, err)
	assert.Equal(t, step2, wfhistory.LastNodeSession(runSid), "空 session_id 的行不能选中")

	// 空运行会话 id / 不存在的运行：返回空串，不报错。
	assert.Equal(t, "", wfhistory.LastNodeSession(""))
	assert.Equal(t, "", wfhistory.LastNodeSession("no-such-run-session"))
}

// NodeTargets 是会话搜索命中节点会话时用来跳转的归属信息：运行会话 id、
// 节点、那次执行。同一条会话对应多条执行记录时取最新那次。
func TestNodeTargets(t *testing.T) {
	setupDB(t)

	runSid := helperCreateSessionWithType(t, "workflow")
	nodeOld := helperCreateSessionWithType(t, "workflow_node")
	nodeNew := helperCreateSessionWithType(t, "workflow_node")
	orphan := helperCreateSessionWithType(t, "workflow_node")

	_, err := store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id)
		 VALUES ('wfr-nt', 'wf-1', '{}', 'succeeded', ?)`, runSid)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id, started_at)
		 VALUES ('wfn-old', 'wfr-nt', 'n1', '甲', 'succeeded', ?, '2026-01-01 09:00:00')`, nodeOld)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id, started_at)
		 VALUES ('wfn-new', 'wfr-nt', 'n1', '甲', 'succeeded', ?, '2026-01-01 10:00:00')`, nodeNew)
	require.NoError(t, err)

	got := wfhistory.NodeTargets([]string{nodeOld, nodeNew, orphan})
	require.Contains(t, got, nodeOld)
	require.Contains(t, got, nodeNew)
	assert.Equal(t, runSid, got[nodeNew].RunSessionID)
	assert.Equal(t, "n1", got[nodeNew].NodeID)
	assert.Equal(t, "甲", got[nodeNew].NodeName)
	assert.Equal(t, "wfn-new", got[nodeNew].ExecID)
	assert.False(t, got[nodeNew].RunArchived)
	// 没登记在任何运行里的节点会话不出现在结果里。
	assert.NotContains(t, got, orphan)
	assert.Empty(t, wfhistory.NodeTargets(nil))
}

// NodeTargets 读不到库（表被关掉）时返回空表，不 panic、不报错——会话搜索
// 命中节点会话时的归属是增强信息，拿不到就退化。
func TestNodeTargets_DegradesWhenQueryFails(t *testing.T) {
	setupDB(t)
	store.Close()

	got := wfhistory.NodeTargets([]string{"node-1"})
	assert.Empty(t, got)
}

// 一条节点会话对应多条执行记录时只取最新那条（按 started_at 降序）：
// 重复命中的行被跳过，而不是让较旧的一次覆盖它。
func TestNodeTargets_TakesNewestPerSession(t *testing.T) {
	setupDB(t)

	runSid := helperCreateSessionWithType(t, "workflow")
	nodeSid := helperCreateSessionWithType(t, "workflow_node")

	_, err := store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id)
		 VALUES ('wfr-nt2', 'wf-1', '{}', 'succeeded', ?)`, runSid)
	require.NoError(t, err)
	for _, row := range []struct{ id, started string }{
		{"wfn-a", "2026-01-01 09:00:00"},
		{"wfn-b", "2026-01-01 10:00:00"},
		{"wfn-c", "2026-01-01 08:00:00"},
	} {
		_, err = store.WriteExec(
			`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id, started_at)
			 VALUES (?, 'wfr-nt2', 'n1', '甲', 'succeeded', ?, ?)`, row.id, nodeSid, row.started)
		require.NoError(t, err)
	}

	got := wfhistory.NodeTargets([]string{nodeSid})
	require.Contains(t, got, nodeSid)
	assert.Equal(t, "wfn-b", got[nodeSid].ExecID, "the newest execution must win")
}

// 运行会话被归档时归属信息要带出来（会话列表靠它把归档行画成归档态）。
func TestNodeTargets_ReportsArchivedRun(t *testing.T) {
	setupDB(t)

	runSid := helperCreateSessionWithType(t, "workflow")
	nodeSid := helperCreateSessionWithType(t, "workflow_node")
	_, err := store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, status, session_id)
		 VALUES ('wfr-nt3', 'wf-1', '{}', 'succeeded', ?)`, runSid)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, status, session_id, started_at)
		 VALUES ('wfn-arch', 'wfr-nt3', 'n1', '甲', 'succeeded', ?, '2026-01-01 09:00:00')`, nodeSid)
	require.NoError(t, err)
	_, err = store.WriteExec(`UPDATE chat_sessions SET archived = 1 WHERE id = ?`, runSid)
	require.NoError(t, err)

	got := wfhistory.NodeTargets([]string{nodeSid})
	require.Contains(t, got, nodeSid)
	assert.True(t, got[nodeSid].RunArchived)
}
