package workflow

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"clawbench/internal/apphost"
)

// appsync.go 把托管应用清单里声明的 workflows[] 写成 workflows 表里的真流程。
//
// 和 appagents 同一套归属：id 是 app.<应用id>.<清单里的 id>，source_app /
// source_key 记录归属，升级时按清单覆盖、卸载时收回。区别是流程只读——它属于
// 应用，用户要改就复制一份（复制出来的是普通流程）。
//
// 应用流程是全局的（project_id = 0）：项目是按目录划分的，应用却装在数据目录
// 里、不属于任何项目，所以每个项目的流程列表都能看到它、都能运行。

// AppWorkflowID 拼应用流程的平台 id，规则与智能体一致。
func AppWorkflowID(appID, key string) string { return "app." + appID + "." + key }

// AppWorkflowSummary 是给应用详情页 / 应用页面（app.self）的流程摘要。
type AppWorkflowSummary struct {
	// ID 是清单里写的 id（应用内唯一）。
	ID string `json:"id"`
	// WorkflowID 是平台流程 id，打开 / 运行流程时用它。
	WorkflowID  string `json:"workflowId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SummariesFor 返回清单里声明的工作流摘要（不读库：清单就是事实来源）。
func SummariesFor(m *apphost.Manifest) []AppWorkflowSummary {
	if m == nil {
		return nil
	}
	out := make([]AppWorkflowSummary, 0, len(m.Workflows))
	for _, w := range m.Workflows {
		out = append(out, AppWorkflowSummary{
			ID:          w.ID,
			WorkflowID:  AppWorkflowID(m.ID, w.ID),
			Name:        w.Name,
			Description: w.Description,
		})
	}
	return out
}

// SyncApps 对所有已安装应用对一次账，并清掉已消失应用留下的流程行。
func SyncApps(reg *apphost.Registry) error {
	if reg == nil || !dbReady() {
		return nil
	}
	installed := make(map[string]bool)
	for _, m := range reg.List() {
		installed[m.ID] = true
		if err := SyncApp(reg, m.ID); err != nil {
			return err
		}
	}
	apps, err := appWorkflowOwners()
	if err != nil {
		return err
	}
	for _, appID := range apps {
		if installed[appID] {
			continue
		}
		if err := DeleteForApp(appID); err != nil {
			return err
		}
	}
	return nil
}

// SyncApp 把单个应用清单里的工作流同步进库（幂等，内容没变不写）。
//
// 图不合法（结构错误、未知字段）直接报错：新装时由安装流程回滚，升级时只记
// 告警——与智能体同步同一口径。清单里已删掉的工作流在这里被删除。
func SyncApp(reg *apphost.Registry, appID string) error {
	if reg == nil || !dbReady() {
		return nil
	}
	m, ok := reg.Get(appID)
	if !ok {
		return DeleteForApp(appID)
	}
	appDir := reg.Dir(m.ID)
	desired := make(map[string]bool, len(m.Workflows))
	for i := range m.Workflows {
		w := &m.Workflows[i]
		raw, err := workflowGraphBytes(w, appDir)
		if err != nil {
			return fmt.Errorf("app %s workflow %s: %w", m.ID, w.ID, err)
		}
		g, err := parseGraph(raw)
		if err != nil {
			return fmt.Errorf("app %s workflow %s: %w", m.ID, w.ID, err)
		}
		if issues := validateGraph(g); len(issues) > 0 {
			return fmt.Errorf("app %s workflow %s: %s", m.ID, w.ID, issues[0].Message)
		}
		if err := upsertAppWorkflow(AppWorkflowID(m.ID, w.ID), m.ID, w.ID, w.Name, w.Description, g); err != nil {
			return fmt.Errorf("app %s workflow %s: %w", m.ID, w.ID, err)
		}
		desired[w.ID] = true
	}
	keys, err := appWorkflowKeys(m.ID)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if desired[key] {
			continue
		}
		if err := deleteWorkflow(AppWorkflowID(m.ID, key)); err != nil {
			return err
		}
	}
	return nil
}

// DeleteForApp 收回某个应用的全部流程行。运行记录不删（它们自带图快照与流程名）。
func DeleteForApp(appID string) error {
	if strings.TrimSpace(appID) == "" || !dbReady() {
		return nil
	}
	_, err := writeExec(`DELETE FROM workflows WHERE source_app = ?`, appID)
	return err
}

// workflowGraphBytes 取一条声明对应的图 JSON：file 读文件，否则用内联 graph。
func workflowGraphBytes(w *apphost.AppWorkflow, appDir string) ([]byte, error) {
	if strings.TrimSpace(w.File) == "" {
		return []byte(w.Graph), nil
	}
	p, err := apphost.ResolveExistingPath(appDir, w.File)
	if err != nil {
		return nil, fmt.Errorf("file: %w", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}
	if len(data) > apphost.MaxAppWorkflowBytes {
		return nil, fmt.Errorf("file is larger than 256KB")
	}
	return data, nil
}

// upsertAppWorkflow 写入或更新一条应用流程。
//
// 内容没变就不写：列表同步每次都会跑，无谓的 UPDATE 会把 updated_at 顶到最新，
// 流程列表（按更新时间倒序）就会一直跳。
func upsertAppWorkflow(id, appID, key, name, description string, g Graph) error {
	gj, err := marshalGraph(g)
	if err != nil {
		return err
	}
	existing, err := getWorkflow(id)
	if err != nil {
		return err
	}
	if existing == nil {
		ts := now()
		_, err = writeExec(
			`INSERT INTO workflows (`+workflowCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, 0, name, description, gj, WorkflowNameSourceCustom, appID, key, ts, ts,
		)
		return err
	}
	if existing.SourceApp != appID {
		// 同 id 但不是这个应用的流程（多半是用户手动建的同名流程）：不覆盖。
		return fmt.Errorf("workflow id %q is already used by another workflow", id)
	}
	if existing.Name == name && existing.Description == description && existing.SourceApp == appID && existing.SourceKey == key && graphJSONEqual(existing.Graph, g) {
		return nil
	}
	_, err = writeExec(
		`UPDATE workflows SET name = ?, description = ?, graph_json = ?, source_key = ?, name_source = ?, updated_at = ? WHERE id = ?`,
		name, description, gj, key, WorkflowNameSourceCustom, now(), id,
	)
	return err
}

func graphJSONEqual(a, b Graph) bool {
	aj, err1 := marshalGraph(a)
	bj, err2 := marshalGraph(b)
	return err1 == nil && err2 == nil && aj == bj
}

// appWorkflowKeys 返回某个应用当前拥有的流程 key。
func appWorkflowKeys(appID string) ([]string, error) {
	rows, err := readDB().Query(`SELECT source_key FROM workflows WHERE source_app = ?`, appID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// appWorkflowOwners 返回当前有流程行的全部应用 id（排好序，便于对账）。
func appWorkflowOwners() ([]string, error) {
	rows, err := readDB().Query(`SELECT DISTINCT source_app FROM workflows WHERE source_app <> ''`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}
