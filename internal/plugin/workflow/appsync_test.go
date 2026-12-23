package workflow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// writeApp 在 appsDir 下造一个最小应用（纯前端清单），返回注册表。
func writeApp(t *testing.T, appsDir, appID string, wfJSON string) *apphost.Registry {
	t.Helper()
	dir := filepath.Join(appsDir, appID)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	manifest := `{"id":"` + appID + `","name":"测试应用","kind":"frontend","workflows":[` +
		`{"id":"weekly","name":"周报整理","description":"每周汇总","file":"workflows/weekly.json"}` +
		`]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644))
	if wfJSON != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "workflows"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "workflows", "weekly.json"), []byte(wfJSON), 0o644))
	}
	reg := apphost.NewRegistry(appsDir)
	require.NoError(t, reg.Reload())
	return reg
}

const appWorkflowJSON = `{"version":1,"nodes":[
  {"id":"n1","type":"agent","name":"写","x":40,"y":60,"agentId":"a1","prompt":"写周报"},
  {"id":"n2","type":"script","name":"存","x":260,"y":60,"script":"echo done"}
],"edges":[{"id":"e1","from":"n1","to":"n2"}]}`

func TestSyncAppCreatesReadOnlyGlobalWorkflow(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	appsDir := t.TempDir()
	reg := writeApp(t, appsDir, "demo-app", appWorkflowJSON)
	require.NoError(t, SyncApp(reg, "demo-app"))

	wf, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.NotNil(t, wf, "应用工作流应落库")
	require.Equal(t, "demo-app", wf.SourceApp)
	require.Equal(t, "weekly", wf.SourceKey)
	require.Equal(t, "周报整理", wf.Name)
	require.Equal(t, int64(0), wf.ProjectID, "应用流程是全局的")
	require.Len(t, wf.Graph.Nodes, 2)

	// 任意项目都能在列表里看到它。
	list, err := listWorkflows(projectID)
	require.NoError(t, err)
	found := false
	for _, w := range list {
		if w.ID == "app.demo-app.weekly" {
			found = true
		}
	}
	require.True(t, found, "应用工作流应对所有项目可见")

	// 再次同步内容没变：不写库（updated_at 不变）。
	before := wf.UpdatedAt
	require.NoError(t, SyncApp(reg, "demo-app"))
	again, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.Equal(t, before, again.UpdatedAt, "内容没变不应刷新 updated_at")
}

func TestSyncAppUpdatesAndRemoves(t *testing.T) {
	useRouteFixtureDB(t)
	appsDir := t.TempDir()
	reg := writeApp(t, appsDir, "demo-app", appWorkflowJSON)
	require.NoError(t, SyncApp(reg, "demo-app"))

	// 改清单：换名字、换图。
	dir := filepath.Join(appsDir, "demo-app")
	manifest := `{"id":"demo-app","name":"测试应用","kind":"frontend","workflows":[` +
		`{"id":"weekly","name":"周报 v2","graph":{"version":1,"nodes":[{"id":"n1","type":"script","script":"echo v2"}],"edges":[]}}` +
		`]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644))
	require.NoError(t, reg.Reload())
	require.NoError(t, SyncApp(reg, "demo-app"))

	wf, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.Equal(t, "周报 v2", wf.Name)
	require.Len(t, wf.Graph.Nodes, 1)

	// 清单里不再声明 → 同步时删掉这一行。
	manifest = `{"id":"demo-app","name":"测试应用","kind":"frontend","workflows":[]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644))
	require.NoError(t, reg.Reload())
	require.NoError(t, SyncApp(reg, "demo-app"))
	gone, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.Nil(t, gone, "清单里删掉的流程应被收回")
}

func TestSyncAppRejectsInvalidGraph(t *testing.T) {
	useRouteFixtureDB(t)
	appsDir := t.TempDir()

	// 未知字段（后端拒绝拼错的字段名）。
	reg := writeApp(t, appsDir, "bad-app", `{"version":1,"nodes":[{"id":"n1","type":"script","script":"x","bogus":1}],"edges":[]}`)
	err := SyncApp(reg, "bad-app")
	require.Error(t, err)
	require.Contains(t, err.Error(), "bogus")

	// 结构错误：边指向不存在的节点。
	reg2 := writeApp(t, t.TempDir(), "bad-app2", `{"version":1,"nodes":[{"id":"n1","type":"script","script":"x"}],"edges":[{"id":"e1","from":"n1","to":"nope"}]}`)
	err = SyncApp(reg2, "bad-app2")
	require.Error(t, err)
	require.Contains(t, err.Error(), "不存在")
}

func TestSyncAppsRemovesOrphansAndDeleteForApp(t *testing.T) {
	useRouteFixtureDB(t)
	appsDir := t.TempDir()
	reg := writeApp(t, appsDir, "demo-app", appWorkflowJSON)
	require.NoError(t, SyncApps(reg))

	wf, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.NotNil(t, wf)

	// 应用被手动删掉目录：下一次对账把流程行清掉。
	require.NoError(t, os.RemoveAll(filepath.Join(appsDir, "demo-app")))
	require.NoError(t, reg.Reload())
	require.NoError(t, SyncApps(reg))
	gone, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.Nil(t, gone)

	// 显式收回（卸载应用时走这条）。
	reg2 := writeApp(t, appsDir, "demo-app", appWorkflowJSON)
	require.NoError(t, SyncApp(reg2, "demo-app"))
	require.NoError(t, DeleteForApp("demo-app"))
	gone, err = getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.Nil(t, gone)
}

func TestSyncAppDoesNotOverwriteUserWorkflow(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	// 用户自己建了一条 id 恰好相同的流程（理论上不该发生）：应用同步不能覆盖它。
	require.NoError(t, insertWorkflow(&Workflow{
		ID: "app.demo-app.weekly", ProjectID: projectID, Name: "用户的流程", Graph: workflowGraph(),
	}))

	reg := writeApp(t, t.TempDir(), "demo-app", appWorkflowJSON)
	err = SyncApp(reg, "demo-app")
	require.Error(t, err)
	require.Contains(t, err.Error(), "already used")
	wf, err := getWorkflow("app.demo-app.weekly")
	require.NoError(t, err)
	require.Equal(t, "用户的流程", wf.Name, "用户自己的流程不能被应用同步改写")
}

func TestAppWorkflowRoutesReadOnlyAcrossProjects(t *testing.T) {
	useRouteFixtureDB(t)
	appsDir := t.TempDir()
	reg := writeApp(t, appsDir, "demo-app", appWorkflowJSON)
	require.NoError(t, SyncApp(reg, "demo-app"))

	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 项目 A 装出来的流程，在项目 B 里也能读、能检查。
	projectA := newProjectDir(t)
	projectB := newProjectDir(t)
	_ = projectA
	w := r.serve(t, newReq(t, "GET", "/api/workflows/app.demo-app.weekly", projectB, nil))
	require.Equal(t, 200, w.Code, w.Body.String())
	var detail struct {
		ID        string `json:"id"`
		SourceApp string `json:"sourceApp"`
		SourceKey string `json:"sourceKey"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.Equal(t, "demo-app", detail.SourceApp)
	require.Equal(t, "weekly", detail.SourceKey)

	w = r.serve(t, newReq(t, "GET", "/api/workflows/app.demo-app.weekly/check", projectB, nil))
	require.Equal(t, 200, w.Code, w.Body.String())

	// 改图、改名、删除都拒绝（403）。
	putBody := map[string]any{"name": "改名", "graph": workflowGraph()}
	w = r.serve(t, newReq(t, "PUT", "/api/workflows/app.demo-app.weekly", projectB, putBody))
	require.Equal(t, 403, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "只读")

	w = r.serve(t, newReq(t, "PATCH", "/api/workflows/app.demo-app.weekly", projectB, map[string]any{"name": "x"}))
	require.Equal(t, 403, w.Code)

	w = r.serve(t, newReq(t, "DELETE", "/api/workflows/app.demo-app.weekly", projectB, nil))
	require.Equal(t, 403, w.Code)

	// 列表里带上来源，前端据此打「来自应用」角标。
	w = r.serve(t, newReq(t, "GET", "/api/workflows", projectB, nil))
	require.Equal(t, 200, w.Code)
	var list struct {
		Workflows []struct {
			ID        string `json:"id"`
			SourceApp string `json:"sourceApp"`
		} `json:"workflows"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	found := false
	for _, wf := range list.Workflows {
		if wf.ID == "app.demo-app.weekly" {
			found = true
			require.Equal(t, "demo-app", wf.SourceApp)
		}
	}
	require.True(t, found)
}

func TestSummariesForManifest(t *testing.T) {
	m := &apphost.Manifest{
		ID: "demo-app",
		Workflows: []apphost.AppWorkflow{
			{ID: "weekly", Name: "周报整理", Description: "每周汇总"},
		},
	}
	got := SummariesFor(m)
	require.Len(t, got, 1)
	require.Equal(t, "weekly", got[0].ID)
	require.Equal(t, "app.demo-app.weekly", got[0].WorkflowID)
	require.Equal(t, "周报整理", got[0].Name)
	require.Empty(t, SummariesFor(nil))
}

// An app-owned workflow is global (project_id=0) and must be RUNNABLE from any
// project — loadOwnedWorkflow already allows that, but CreateRun kept the plain
// "belongs to another project" check and returned 403, so an app workflow could
// never actually run (found in the browser walkthrough: installing an app with
// a workflow listed it and let you open it, but Run always failed).
func TestCreateRun_AppWorkflowRunsInAnyProject(t *testing.T) {
	useRouteFixtureDB(t)
	// CreateRun 要建一条运行会话（chat_sessions），夹具库默认没有这张表。
	_, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS chat_sessions (
		id TEXT PRIMARY KEY,
		project_id INTEGER NOT NULL,
		backend TEXT NOT NULL,
		title TEXT NOT NULL,
		agent_id TEXT DEFAULT '',
		agent_source TEXT DEFAULT '',
		model TEXT DEFAULT '',
		session_type TEXT NOT NULL DEFAULT 'chat',
		archived INTEGER NOT NULL DEFAULT 0,
		title_source TEXT NOT NULL DEFAULT '',
		external_session_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	// 一张只含 script 节点的图（不需要真实专家，测试库里没有 agent 集合）。
	appsDir := t.TempDir()
	reg := writeApp(t, appsDir, "demo-app", `{"version":1,"nodes":[
		{"id":"n1","type":"script","name":"存","x":40,"y":60,"scriptLanguage":"shell","script":"echo done"}
	],"edges":[]}`)
	require.NoError(t, SyncApp(reg, "demo-app"))

	run, err := CreateRun(StartParams{
		WorkflowID:  "app.demo-app.weekly",
		ProjectPath: project,
		Input:       "",
	})
	require.NoError(t, err, "an app workflow must be runnable in any project")
	require.Equal(t, projectID, run.ProjectID, "the RUN belongs to the calling project")
	require.Equal(t, "app.demo-app.weekly", run.WorkflowID)
}
