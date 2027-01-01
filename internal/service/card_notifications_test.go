package service

import (
	"sync"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 一张卡开始等人 → card_pending（带卡片 id / 标题 / 详情）；结算后 → card_resolved，
// 补发用的 card_pending 行也被清掉（别让离线客户端收到一个早就结束的等待）。
func TestCardRegistryEventsEmitCardStatuses(t *testing.T) {
	db := setupPushNotificationTest(t, "session-card-notify")

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "card-notify-client", "")

	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	cardID, out, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: "session-card-notify",
		Tag:       "confirm",
		Title:     "删除任务",
		Detail:    "任务「每日备份」",
		Channel:   "waiter",
	})
	require.NoError(t, err)

	// card_pending 广播出去了，字段就是通知要用的那三个。
	var pendingData *ws.SessionUpdateData
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "session_update" {
				continue
			}
			if d, ok := ev.Data.(*ws.SessionUpdateData); ok && d.Status == ws.StatusCardPending {
				pendingData = d
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "opening a card must announce card_pending")
	assert.Equal(t, "session-card-notify", pendingData.SessionID)
	assert.Equal(t, cardID, pendingData.CardID)
	assert.Equal(t, "删除任务", pendingData.CardTitle)
	assert.Equal(t, "任务「每日备份」", pendingData.CardDetail)

	// 离线补发队列里也有一条 card_pending（带卡片 id），结清后应被删掉。
	var payload string
	require.NoError(t, db.QueryRow(
		"SELECT payload FROM pending_events WHERE event_type = 'session_update'",
	).Scan(&payload))
	assert.Contains(t, payload, cardID)

	// 用户作答 → card_resolved 广播，等待者拿到答案，待处理的 card_pending 行消失。
	require.NoError(t, cardreq.Default().Settle("session-card-notify", cardID, nil))
	select {
	case res := <-out:
		assert.Equal(t, cardreq.StateSettled, res.State)
	case <-time.After(time.Second):
		t.Fatal("the waiter must be woken")
	}

	var sawResolved bool
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "session_update" {
				continue
			}
			if d, ok := ev.Data.(*ws.SessionUpdateData); ok && d.Status == ws.StatusCardResolved && d.CardID == cardID {
				sawResolved = true
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "resolving a card must announce card_resolved")
	assert.True(t, sawResolved)

	require.Eventually(t, func() bool {
		return pendingEventCount(t, db) == 0
	}, time.Second, 10*time.Millisecond, "the stored card_pending event must be dropped once the card is done")
}

// A card opened by a workflow NODE (MCP confirmation / credential request carry
// the hidden node row) must be announced on the RUN session and name the node:
// the notification click then lands on that node's view instead of the run
// overview (which has no node header).
func TestCardPendingCarriesWorkflowNodeTarget(t *testing.T) {
	cleanup := notificationWriteTestDB(t)
	defer cleanup()

	pid := store.ProjectIDForTest(t, "/proj")
	for _, row := range []struct{ id, typ string }{
		{"run-session", "workflow"},
		{"node-row", "workflow_node"},
	} {
		_, err := store.WriteExec(
			`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, ?, 'claude', '', ?)`,
			row.id, pid, row.typ,
		)
		require.NoError(t, err)
	}
	_, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS workflow_runs (
		id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL, workflow_name TEXT NOT NULL DEFAULT '',
		project_id INTEGER NOT NULL DEFAULT 0, snapshot_json TEXT NOT NULL DEFAULT '{}',
		state_json TEXT NOT NULL DEFAULT '{}', input TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'running', wait_reason TEXT NOT NULL DEFAULT '',
		trigger TEXT NOT NULL DEFAULT 'manual', trigger_ref TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '', total_nodes INTEGER NOT NULL DEFAULT 0,
		done_nodes INTEGER NOT NULL DEFAULT 0, skipped_nodes INTEGER NOT NULL DEFAULT 0,
		current_node TEXT NOT NULL DEFAULT '', round INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', started_at DATETIME, finished_at TEXT NOT NULL DEFAULT '',
		updated_at DATETIME)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE IF NOT EXISTS workflow_run_nodes (
		id TEXT PRIMARY KEY, run_id TEXT NOT NULL, node_id TEXT NOT NULL,
		node_name TEXT NOT NULL DEFAULT '', node_type TEXT NOT NULL DEFAULT 'agent',
		agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		iteration INTEGER NOT NULL DEFAULT 0, attempt INTEGER NOT NULL DEFAULT 0,
		exec_seq INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'running',
		session_id TEXT NOT NULL DEFAULT '', message_id INTEGER NOT NULL DEFAULT 0,
		input_prompt TEXT NOT NULL DEFAULT '', output TEXT NOT NULL DEFAULT '',
		error TEXT NOT NULL DEFAULT '', started_at DATETIME, finished_at TEXT)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, workflow_id, session_id) VALUES ('wfr-1', 'wf-1', 'run-session')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, run_id, node_id, node_name, session_id) VALUES ('wfn-1', 'wfr-1', 'n1', '起草', 'node-row')`)
	require.NoError(t, err)

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)
	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "wf-card-client", "")

	cardreq.SetTimelineSessionResolver(ResolveTimelineSessionID)
	t.Cleanup(func() { cardreq.SetTimelineSessionResolver(nil) })
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	_, _, err = cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: "node-row",
		CardID:    "card-wf-1",
		Tag:       "confirm",
		Title:     "删除任务",
		Channel:   "waiter",
	})
	require.NoError(t, err)

	var pendingData *ws.SessionUpdateData
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "session_update" {
				continue
			}
			if d, ok := ev.Data.(*ws.SessionUpdateData); ok && d.Status == ws.StatusCardPending {
				pendingData = d
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "opening a card must announce card_pending")

	assert.Equal(t, "run-session", pendingData.SessionID, "the card is announced on the run session, not the hidden node row")
	require.NotNil(t, pendingData.WorkflowNode)
	assert.Equal(t, "run-session", pendingData.WorkflowNode.RunSessionID)
	assert.Equal(t, "n1", pendingData.WorkflowNode.NodeID)
	assert.Equal(t, "起草", pendingData.WorkflowNode.NodeName)
	assert.Equal(t, "wfn-1", pendingData.WorkflowNode.ExecID)
	assert.Equal(t, "node-row", pendingData.WorkflowNode.SessionID)
}
