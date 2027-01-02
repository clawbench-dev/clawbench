package db

import (
	"encoding/json"
	"log/slog"
	"strings"

	"clawbench/internal/store"
)

// migWorkflowGraphCleanup is the ledger name of the workflow state-model cleanup.
const migWorkflowGraphCleanup = "migWorkflowGraphCleanup"

// retiredWorkflowNodeKeys 是旧状态模型留在 graph_json / snapshot_json 节点上的键：
// 已删除的脚本节点字段、更早的 clarify / confirm / confirmBeforeNext，以及从没实现
// 过的重试配置。新模型里这些键既不解码也不保存，严格解码遇到它们会直接报错，
// 所以升级时一次洗净。
var retiredWorkflowNodeKeys = []string{
	"scriptLanguage", "script", "clarify", "confirm", "confirmBeforeNext",
	"maxRetries", "retryDelaySec",
}

// retiredWorkflowStateKeys 是 state_json 账本里随旧模型删掉的键。
var retiredWorkflowStateKeys = []string{"rerun", "rerunWave", "rerunNote", "askCounts"}

// retiredWorkflowEdgeKeys 是边上的退休键：when（旧「什么时候走」）与 default
// （默认边，已整块删除）。
var retiredWorkflowEdgeKeys = []string{"when", "default"}

// CleanupWorkflowGraphJSON 把一份图 JSON 里退休的节点键与边的退休键删掉，返回
// 新 JSON 与是否改动过。解析失败返回 (nil, false)。不认识的键原样留着。
func CleanupWorkflowGraphJSON(raw []byte) ([]byte, bool) { //nolint:gocognit,gocyclo // 逐字段归一旧图 JSON，顺序分支多，拆分只会把共享状态搬进结构体
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, false
	}
	changed := false
	if nodesRaw, ok := top["nodes"]; ok {
		if items, ok := rawObjectList(nodesRaw); ok {
			ch := false
			for _, item := range items {
				for _, k := range retiredWorkflowNodeKeys {
					if _, has := item[k]; has {
						delete(item, k)
						ch = true
					}
				}
			}
			if ch {
				if b, err := json.Marshal(items); err == nil {
					top["nodes"] = b
					changed = true
				}
			}
		}
	}
	if edgesRaw, ok := top["edges"]; ok {
		if items, ok := rawObjectList(edgesRaw); ok {
			ch := false
			for _, item := range items {
				for _, k := range retiredWorkflowEdgeKeys {
					if _, has := item[k]; has {
						delete(item, k)
						ch = true
					}
				}
			}
			if ch {
				if b, err := json.Marshal(items); err == nil {
					top["edges"] = b
					changed = true
				}
			}
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(top)
	if err != nil {
		return nil, false
	}
	return out, true
}

// rawObjectList 把一段 JSON 数组解成逐项对象（不是数组 / 有项不是对象返回 false）。
func rawObjectList(raw json.RawMessage) ([]map[string]json.RawMessage, bool) {
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, false
	}
	return items, true
}

// MigrateWorkflowGraphCleanup 是工作流状态模型重做（节点只有待开始 / 执行中 /
// 已暂停 / 已完成 / 已跳过，没有失败、没有重跑）的一次性数据清洗：
//
//   - workflows.graph_json 与 workflow_runs.snapshot_json：节点删退休键、边删 when；
//   - workflow_runs.status / workflow_run_nodes.status：waiting_input / failed /
//     interrupted 一律改成 paused；
//   - workflow_runs.state_json：删 rerun / rerunWave / rerunNote / askCounts；
//     账本 nodeStatuses 里的旧状态值同样归一成 paused。
//
// 幂等：洗过之后没有可改的行。解析不了的行跳过并告警（不硬失败，免得整库起不来）。
func MigrateWorkflowGraphCleanup() bool {
	ok := true
	ok = cleanupWorkflowJSONTable("workflows", "graph_json", "id") && ok
	ok = cleanupWorkflowJSONTable("workflow_runs", "snapshot_json", "id") && ok
	ok = cleanupWorkflowStateJSON() && ok
	if _, err := store.WriteExec(
		`UPDATE workflow_runs SET status = 'paused' WHERE status IN ('waiting_input','failed','interrupted')`,
	); err != nil {
		slog.Error("workflow graph cleanup: normalize run status failed", "err", err)
		ok = false
	}
	if _, err := store.WriteExec(
		`UPDATE workflow_run_nodes SET status = 'paused' WHERE status IN ('waiting_input','failed','interrupted')`,
	); err != nil {
		slog.Error("workflow graph cleanup: normalize node status failed", "err", err)
		ok = false
	}
	return ok
}

// cleanupWorkflowJSONTable 清洗一张表里某列的图 JSON。
func cleanupWorkflowJSONTable(table, column, idColumn string) bool {
	updates, ok := collectWorkflowGraphUpdates(table, column, idColumn)
	if !ok {
		return false
	}
	for _, u := range updates {
		if _, werr := store.WriteExec(`UPDATE `+table+` SET `+column+` = ? WHERE `+idColumn+` = ?`, u.raw, u.id); werr != nil {
			slog.Error("workflow graph cleanup: update failed", "table", table, "id", u.id, "err", werr)
			return false
		}
	}
	return true
}

type workflowGraphUpdate struct{ id, raw string }

// collectWorkflowGraphUpdates 读出并清洗一张表的图 JSON 列，返回待写回的更新。
// 读连接在函数返回时关闭，写回在关闭之后才做（避免读锁压住写事务）。
func collectWorkflowGraphUpdates(table, column, idColumn string) ([]workflowGraphUpdate, bool) {
	rows, err := store.ReadDB().Query(`SELECT ` + idColumn + `, ` + column + ` FROM ` + table)
	if err != nil {
		slog.Error("workflow graph cleanup: read failed", "table", table, "err", err)
		return nil, false
	}
	defer func() { _ = rows.Close() }()
	var updates []workflowGraphUpdate
	for rows.Next() {
		var id, raw string
		if serr := rows.Scan(&id, &raw); serr != nil {
			slog.Error("workflow graph cleanup: scan failed", "table", table, "err", serr)
			return nil, false
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		out, changed := CleanupWorkflowGraphJSON([]byte(raw))
		if !changed {
			continue
		}
		updates = append(updates, workflowGraphUpdate{id: id, raw: string(out)})
	}
	if err := rows.Err(); err != nil {
		slog.Error("workflow graph cleanup: iterate failed", "table", table, "err", err)
		return nil, false
	}
	return updates, true
}

// cleanupWorkflowStateJSON 删 state_json 账本里的退休键。
func cleanupWorkflowStateJSON() bool {
	updates, ok := collectWorkflowStateUpdates()
	if !ok {
		return false
	}
	for _, u := range updates {
		if _, werr := store.WriteExec(`UPDATE workflow_runs SET state_json = ? WHERE id = ?`, u.raw, u.id); werr != nil {
			slog.Error("workflow graph cleanup: update state failed", "id", u.id, "err", werr)
			return false
		}
	}
	return true
}

// collectWorkflowStateUpdates 读出并清洗 workflow_runs 的 state_json 账本，
// 返回待写回的更新。读连接在返回前关闭，写回在关闭之后才做。
func collectWorkflowStateUpdates() ([]workflowGraphUpdate, bool) { //nolint:gocognit,gocyclo // 逐行清洗账本，键值归一顺序分支多
	rows, err := store.ReadDB().Query(`SELECT id, state_json FROM workflow_runs`)
	if err != nil {
		slog.Error("workflow graph cleanup: read state failed", "err", err)
		return nil, false
	}
	defer func() { _ = rows.Close() }()
	var updates []workflowGraphUpdate
	for rows.Next() {
		var id, raw string
		if serr := rows.Scan(&id, &raw); serr != nil {
			slog.Error("workflow graph cleanup: scan state failed", "err", serr)
			return nil, false
		}
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var m map[string]json.RawMessage
		if jerr := json.Unmarshal([]byte(raw), &m); jerr != nil || m == nil {
			slog.Warn("workflow graph cleanup: unparsable state skipped", "id", id)
			continue
		}
		changed := false
		for _, k := range retiredWorkflowStateKeys {
			if _, has := m[k]; has {
				delete(m, k)
				changed = true
			}
		}
		// 账本 nodeStatuses 里的旧状态值同样归一 paused（否则 tryEnd 的 default
		// 分支会把它当未结算、pausedCount 与前端 nodeStatuses 拿到未知值）。
		if nsRaw, has := m["nodeStatuses"]; has {
			var ns map[string]string
			if jerr := json.Unmarshal(nsRaw, &ns); jerr == nil && ns != nil {
				nsChanged := false
				for k, v := range ns {
					if v == "waiting_input" || v == "failed" || v == "interrupted" {
						ns[k] = "paused"
						nsChanged = true
					}
				}
				if nsChanged {
					if b, merr := json.Marshal(ns); merr == nil {
						m["nodeStatuses"] = b
						changed = true
					}
				}
			}
		}
		if !changed {
			continue
		}
		b, merr := json.Marshal(m)
		if merr != nil {
			continue
		}
		updates = append(updates, workflowGraphUpdate{id: id, raw: string(b)})
	}
	if err := rows.Err(); err != nil {
		slog.Error("workflow graph cleanup: iterate state failed", "err", err)
		return nil, false
	}
	return updates, true
}
