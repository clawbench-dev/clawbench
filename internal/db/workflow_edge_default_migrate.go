package db

import (
	"log/slog"
)

// migWorkflowEdgeDefault 是「删掉默认边」的账本名。
const migWorkflowEdgeDefault = "migWorkflowEdgeDefault"

// MigrateWorkflowEdgeDefault 把 workflows.graph_json 与 workflow_runs.snapshot_json
// 里边上的 default 字段删掉（默认边已整块删除，严格解码遇到残留键会直接报错）。
// 幂等：洗过之后没有可改的行。
func MigrateWorkflowEdgeDefault() bool {
	ok := true
	ok = cleanupWorkflowJSONTable("workflows", "graph_json", "id") && ok
	ok = cleanupWorkflowJSONTable("workflow_runs", "snapshot_json", "id") && ok
	if !ok {
		slog.Error("workflow edge default migration failed")
	}
	return ok
}
