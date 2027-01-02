package db

import (
	"encoding/json"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// TestMigrateWorkflowGraphCleanup：旧状态模型的图键（退休节点键、边的 when）、
// 旧状态值（waiting_input / failed / interrupted）与 state_json 里的重跑账本
// 一次洗净；再跑一遍是空操作。
func TestMigrateWorkflowGraphCleanup(t *testing.T) {
	setupTestDBForMigrations(t)

	_, err := store.WriteExec(`CREATE TABLE workflows (
		id TEXT PRIMARY KEY, project_id INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '', graph_json TEXT NOT NULL DEFAULT '{}',
		source_app TEXT NOT NULL DEFAULT '', source_key TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE workflow_runs (
		id TEXT PRIMARY KEY, workflow_id TEXT NOT NULL, workflow_name TEXT NOT NULL DEFAULT '',
		project_id INTEGER NOT NULL DEFAULT 0, snapshot_json TEXT NOT NULL DEFAULT '{}',
		state_json TEXT NOT NULL DEFAULT '{}', input TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL, wait_reason TEXT NOT NULL DEFAULT '', unattended INTEGER NOT NULL DEFAULT 0,
		trigger TEXT NOT NULL DEFAULT 'manual', trigger_ref TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '', total_nodes INTEGER NOT NULL DEFAULT 0,
		done_nodes INTEGER NOT NULL DEFAULT 0, skipped_nodes INTEGER NOT NULL DEFAULT 0,
		current_node TEXT NOT NULL DEFAULT '', round INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		finished_at TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE workflow_run_nodes (
		id TEXT PRIMARY KEY, run_id TEXT NOT NULL, node_id TEXT NOT NULL,
		node_name TEXT NOT NULL DEFAULT '', node_type TEXT NOT NULL DEFAULT 'agent',
		agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		iteration INTEGER NOT NULL DEFAULT 0, exec_seq INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
		message_id INTEGER NOT NULL DEFAULT 0, input_prompt TEXT NOT NULL DEFAULT '',
		output TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
		started_at DATETIME NOT NULL DEFAULT '', finished_at TEXT NOT NULL DEFAULT ''
	)`)
	require.NoError(t, err)

	legacyGraph := `{"version":1,"nodes":[
		{"id":"n1","type":"agent","name":"起草","x":1,"y":2,"prompt":"写","scriptLanguage":"python","script":"x=1",
		 "clarify":true,"confirm":true,"confirmBeforeNext":true,"maxRetries":3,"retryDelaySec":5,"timeoutSec":60},
		{"id":"n2","type":"agent","name":"定稿","x":1,"y":4,"prompt":"改","customUnknownKey":"留着"}
	],"edges":[
		{"id":"e1","from":"n1","to":"n2","when":"failure","condition":{"type":"none"},"label":"改"},
		{"id":"e2","from":"n1","to":"n2","when":"always","condition":{"type":"none"},"default":true}
	]}`
	legacyState := `{"edgeCounts":{"e1":1},"rerun":{"n2":true},"rerunWave":{"n1":true,"n2":true},"rerunNote":"x","askCounts":{"n1":2},"manual":{"n1":"hi"},"nodeStatuses":{"n1":"waiting_input","n2":"failed","n3":"interrupted","n4":"succeeded"}}`

	_, err = store.WriteExec(`INSERT INTO workflows (id, graph_json) VALUES ('wf1', ?)`, legacyGraph)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, graph_json) VALUES ('wf_bad', 'not json')`)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, state_json, status) VALUES ('r1','wf1',?,?,'failed')`,
		legacyGraph, legacyState)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, state_json, status) VALUES ('r2','wf1',?,?,'interrupted')`,
		`{"version":1,"nodes":[],"edges":[]}`, `{}`)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, state_json, status) VALUES ('r3','wf1',?,?,'waiting_input')`,
		`{"version":1,"nodes":[],"edges":[]}`, `{}`)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, snapshot_json, state_json, status) VALUES ('r4','wf1',?,?,'succeeded')`,
		`{"version":1,"nodes":[],"edges":[]}`, `{}`)
	require.NoError(t, err)
	for _, row := range []struct{ id, run, st string }{
		{"rn1", "r1", "failed"},
		{"rn2", "r1", "waiting_input"},
		{"rn3", "r1", "interrupted"},
		{"rn4", "r1", "succeeded"},
		{"rn5", "r1", "skipped"},
	} {
		_, err = store.WriteExec(`INSERT INTO workflow_run_nodes (id, run_id, node_id, status) VALUES (?, ?, 'n1', ?)`, row.id, row.run, row.st)
		require.NoError(t, err)
	}

	require.True(t, MigrateWorkflowGraphCleanup())

	// 图：退休节点键没了，边的 when 没了，不认识的键原样留着。
	var graphJSON string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'wf1'`).Scan(&graphJSON))
	var g map[string]any
	require.NoError(t, json.Unmarshal([]byte(graphJSON), &g))
	nodes := g["nodes"].([]any)
	n1 := nodes[0].(map[string]any)
	for _, k := range []string{"scriptLanguage", "script", "clarify", "confirm", "confirmBeforeNext", "maxRetries", "retryDelaySec"} {
		_, has := n1[k]
		require.False(t, has, "节点退休键 %s 应被删掉", k)
	}
	require.Equal(t, "写", n1["prompt"], "正常字段不动")
	n2 := nodes[1].(map[string]any)
	require.Equal(t, "留着", n2["customUnknownKey"], "不认识的键原样留着")
	for _, e := range g["edges"].([]any) {
		_, has := e.(map[string]any)["when"]
		require.False(t, has, "边的 when 应被删掉")
		_, hasDef := e.(map[string]any)["default"]
		require.False(t, hasDef, "边的 default 应被删掉")
	}

	// 解析不了的行跳过（原样留着），不影响其它行。
	var bad string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'wf_bad'`).Scan(&bad))
	require.Equal(t, "not json", bad)

	// snapshot_json 同样洗掉。
	var snap string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT snapshot_json FROM workflow_runs WHERE id = 'r1'`).Scan(&snap))
	var sg map[string]any
	require.NoError(t, json.Unmarshal([]byte(snap), &sg))
	_, hasScript := sg["nodes"].([]any)[0].(map[string]any)["script"]
	require.False(t, hasScript)
	_, hasWhen := sg["edges"].([]any)[0].(map[string]any)["when"]
	require.False(t, hasWhen)
	_, hasDef := sg["edges"].([]any)[1].(map[string]any)["default"]
	require.False(t, hasDef, "snapshot 的 default 也应被删掉")

	// 状态值归一成 paused。
	st := func(id string) string {
		var s string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT status FROM workflow_runs WHERE id = ?`, id).Scan(&s))
		return s
	}
	require.Equal(t, "paused", st("r1"))
	require.Equal(t, "paused", st("r2"))
	require.Equal(t, "paused", st("r3"))
	require.Equal(t, "succeeded", st("r4"))
	nst := func(id string) string {
		var s string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT status FROM workflow_run_nodes WHERE id = ?`, id).Scan(&s))
		return s
	}
	require.Equal(t, "paused", nst("rn1"))
	require.Equal(t, "paused", nst("rn2"))
	require.Equal(t, "paused", nst("rn3"))
	require.Equal(t, "succeeded", nst("rn4"))
	require.Equal(t, "skipped", nst("rn5"))

	// state_json：退休账本键删掉，其余账本保留。
	var stateJSON string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT state_json FROM workflow_runs WHERE id = 'r1'`).Scan(&stateJSON))
	var state map[string]any
	require.NoError(t, json.Unmarshal([]byte(stateJSON), &state))
	for _, k := range []string{"rerun", "rerunWave", "rerunNote", "askCounts"} {
		_, has := state[k]
		require.False(t, has, "state_json 的 %s 应被删掉", k)
	}
	require.Equal(t, map[string]any{"e1": float64(1)}, state["edgeCounts"], "其它账本不动")
	require.Equal(t, map[string]any{"n1": "hi"}, state["manual"])
	// 账本 nodeStatuses 的旧状态值也归一 paused，已成功的原样留着。
	require.Equal(t, map[string]any{
		"n1": "paused", "n2": "paused", "n3": "paused", "n4": "succeeded",
	}, state["nodeStatuses"])

	// 幂等：再跑一次什么都不变。
	var beforeGraph, beforeState string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'wf1'`).Scan(&beforeGraph))
	require.NoError(t, store.ReadDB().QueryRow(`SELECT state_json FROM workflow_runs WHERE id = 'r1'`).Scan(&beforeState))
	require.True(t, MigrateWorkflowGraphCleanup())
	var afterGraph, afterState string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'wf1'`).Scan(&afterGraph))
	require.NoError(t, store.ReadDB().QueryRow(`SELECT state_json FROM workflow_runs WHERE id = 'r1'`).Scan(&afterState))
	require.Equal(t, beforeGraph, afterGraph)
	require.Equal(t, beforeState, afterState)
}

// TestMigrateWorkflowGraphCleanup_Registered：迁移必须登记在 dataMigrations 里。
func TestMigrateWorkflowGraphCleanup_Registered(t *testing.T) {
	found := false
	for _, m := range dataMigrations {
		if m.name == migWorkflowGraphCleanup {
			found = true
		}
	}
	require.True(t, found, "MigrateWorkflowGraphCleanup 必须登记进 dataMigrations")
}

// TestMigrateWorkflowEdgeDefault：默认边整块删掉后，升级时把图里边上的 default
// 字段洗净（严格解码遇到残留键会报错），再跑一次是空操作。
func TestMigrateWorkflowEdgeDefault(t *testing.T) {
	setupTestDBForMigrations(t)
	_, err := store.WriteExec(`CREATE TABLE workflows (
		id TEXT PRIMARY KEY, graph_json TEXT NOT NULL DEFAULT '{}'
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE workflow_runs (
		id TEXT PRIMARY KEY, snapshot_json TEXT NOT NULL DEFAULT '{}'
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflows (id, graph_json) VALUES ('wf1', ?)`,
		`{"version":1,"nodes":[],"edges":[{"id":"e1","from":"a","to":"b","condition":{"type":"none"},"default":true}]}`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO workflow_runs (id, snapshot_json) VALUES ('r1', ?)`,
		`{"version":1,"nodes":[],"edges":[{"id":"e2","from":"a","to":"b","condition":{"type":"none"},"default":true}]}`)
	require.NoError(t, err)

	require.True(t, MigrateWorkflowEdgeDefault())

	var graphJSON string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'wf1'`).Scan(&graphJSON))
	require.NotContains(t, graphJSON, `"default"`)
	var snapJSON string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT snapshot_json FROM workflow_runs WHERE id = 'r1'`).Scan(&snapJSON))
	require.NotContains(t, snapJSON, `"default"`)

	// 幂等：再跑一次什么都不变。
	require.True(t, MigrateWorkflowEdgeDefault())
	var again string
	require.NoError(t, store.ReadDB().QueryRow(`SELECT graph_json FROM workflows WHERE id = 'wf1'`).Scan(&again))
	require.Equal(t, graphJSON, again)
}
