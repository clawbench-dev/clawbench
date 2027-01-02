package workflow

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// routes_test.go 验证 HTTP 形状（路径、请求/响应字段、错误体）与项目归属。
// 运行/取消这些会碰会话的路径不在这里（见 engine 测试与 E2E）。

// router 把 Mount 收到的路由存起来，按方法+路径手动分发。
type router struct{ routes map[string]http.HandlerFunc }

func newRouter() *router { return &router{routes: map[string]http.HandlerFunc{}} }

// mount 实现 plugins.Mount（测试只关心 Auth）。
func (r *router) mount() plugins.Mount {
	return plugins.Mount{
		Auth:   func(pattern string, h http.HandlerFunc) { r.routes[pattern] = h },
		Public: func(pattern string, h http.HandlerFunc) { r.routes[pattern] = h },
		Raw:    func(pattern string, h http.HandlerFunc) { r.routes[pattern] = h },
	}
}

// serve 找到匹配的 handler（精确或前缀）并执行。
func (r *router) serve(t *testing.T, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	h, ok := r.routes[req.URL.Path]
	if !ok {
		// 前缀路由
		best := ""
		for pattern := range r.routes {
			if len(pattern) < len(req.URL.Path) && req.URL.Path[:len(pattern)] == pattern && len(pattern) > len(best) {
				best = pattern
				h = r.routes[pattern]
				ok = true
			}
		}
	}
	require.True(t, ok, "no route for %s %s", req.Method, req.URL.Path)
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

func newReq(t *testing.T, method, target, projectPath string, body any) *http.Request {
	t.Helper()
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, target, jsonBody(t, body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, target, http.NoBody)
	}
	if projectPath != "" {
		r.AddCookie(&http.Cookie{Name: model.ScopedCookieName("clawbench_project"), Value: url.QueryEscape(projectPath)})
	}
	return r
}

func jsonBody(t *testing.T, v any) io.Reader {
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return bytes.NewReader(b)
}

// workflowGraph 三节点直线图。
func workflowGraph() Graph {
	return lineGraph("a", "b", "c").normalized()
}

// useRouteFixtureDB 给路由测试准备一个真实 store 连接。
//
// 路由处理函数走 httpx.RequireProject → store.ProjectIDForPath，读的是 store
// 的全局连接；useFixtureDB 的内存库只替换本包的 dbHooks，store 仍然没初始化，
// 于是每个请求都 500。这里用临时文件把 store 打开，并让本包的钩子指向同一份
// 连接，两边看到同一张 projects 表。
func useRouteFixtureDB(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wf-routes.db")
	require.NoError(t, store.Open(path))
	_, err := store.WriteExec(workflowFixtureSchema)
	require.NoError(t, err)
	old := dbHooks
	dbHooks.read = func() dbReader { return store.ReadDB() }
	dbHooks.write = func() dbWriter { return store.WriteDB() }
	t.Cleanup(func() {
		dbHooks = old
		store.Close()
	})
}

// newProjectDir 造一个临时项目目录（规范化为真实路径，与 store 的规范化一致）。
// macOS 的 /var → /private/var 是符号链接，EvalSymlinks 让断言拿到服务端实际
// 存下来的那个路径。
func newProjectDir(t *testing.T) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return resolved
}

func TestRoutes_WorkflowCRUD(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 新建
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name":  "评审",
		"graph": workflowGraph(),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.ID)
	require.Equal(t, 3, created.NodeCount)
	require.Equal(t, []string{"claude"}, created.Agents)

	// 列表
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Workflows []workflowSummary `json:"workflows"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Workflows, 1)
	// 列表行要带够卡片上显示的东西：连线数、用到的智能体、缩略图。
	row := list.Workflows[0]
	require.Equal(t, 2, row.EdgeCount)
	require.Equal(t, []string{"claude"}, row.Agents)
	require.NotNil(t, row.Preview)
	require.Len(t, row.Preview.Nodes, 3)
	require.Len(t, row.Preview.Edges, 2)
	require.Equal(t, "agent", row.Preview.Nodes[0].Type)
	require.Nil(t, row.LastRun, "没跑过的流程不带最近运行")

	// 最近运行取开始时间最晚的那条。
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertRun(&Run{
		ID: "r_old", WorkflowID: created.ID, ProjectID: projectID,
		Snapshot: workflowGraph(), Status: RunPaused, TotalNodes: 3, StartedAt: "2026-01-01 10:00:00",
	}))
	require.NoError(t, insertRun(&Run{
		ID: "r_new", WorkflowID: created.ID, ProjectID: projectID,
		Snapshot: workflowGraph(), Status: RunSucceeded, TotalNodes: 3, DoneNodes: 3, StartedAt: "2026-01-02 10:00:00",
	}))
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.NotNil(t, list.Workflows[0].LastRun)
	require.Equal(t, "succeeded", list.Workflows[0].LastRun.Status)
	require.Equal(t, 3, list.Workflows[0].LastRun.DoneNodes)
	require.Contains(t, list.Workflows[0].LastRun.StartedAt, "2026-01-02")

	// 详情
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var detail workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.Len(t, detail.Graph.Nodes, 3)

	// PATCH 改名
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, project, map[string]any{"name": "改名后"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var renamed workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &renamed))
	require.Equal(t, "改名后", renamed.Name)

	// 检查清单
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/check", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var chk struct {
		Issues   []Issue `json:"issues"`
		Runnable bool    `json:"runnable"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chk))
	require.Empty(t, chk.Issues)
	require.True(t, chk.Runnable)

	// 保存（PUT）
	w = r.serve(t, newReq(t, http.MethodPut, "/api/workflows/"+created.ID, project, map[string]any{
		"name":  "改名后",
		"graph": lineGraph("x", "y"),
	}))
	require.Equal(t, http.StatusOK, w.Code)

	// 删除
	w = r.serve(t, newReq(t, http.MethodDelete, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code)

	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestRoutes_WorkflowValidationErrorShape(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 缺入口的环图：保存成功（半成品），但详情里的 issues 列全问题。
	bad := Graph{Version: 1, Nodes: []Node{node("a"), node("b")}}
	bad.Edges = []Edge{edge("e1", "a", "b"), edge("e2", "b", "a")}
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "环", "graph": bad.normalized(),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var saved workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	require.NotEmpty(t, saved.Issues)
	require.Contains(t, msgs(saved.Issues), "入口节点")
	require.Equal(t, IssueKindStructure, saved.Issues[0].Kind)

	// 这份流程不能运行：运行接口 400 + details 带问题清单。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+saved.ID+"/run", project, map[string]any{}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	var body struct {
		Error   string  `json:"error"`
		Code    int     `json:"code"`
		Details []Issue `json:"details"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotEmpty(t, body.Error)
	require.Equal(t, http.StatusBadRequest, body.Code)
	require.NotEmpty(t, body.Details)
}

func TestRoutes_ProjectIsolation(t *testing.T) {
	useRouteFixtureDB(t)
	dirA, dirB := newProjectDir(t), newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", dirA, map[string]any{"name": "A", "graph": workflowGraph()}))
	require.Equal(t, http.StatusOK, w.Code)
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	// 另一个项目读不到。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID, dirB, nil))
	require.Equal(t, http.StatusForbidden, w.Code)

	// 列表也按项目隔离。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows", dirB, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Workflows []workflowSummary `json:"workflows"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Empty(t, list.Workflows)
}

// 作用域：默认局部（只有本项目可见），可以改成全局（所有项目可见、可运行、可改）。
func TestRoutes_WorkflowScope(t *testing.T) {
	useRouteFixtureDB(t)
	dirA, dirB := newProjectDir(t), newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 默认局部。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", dirA, map[string]any{"name": "A", "graph": workflowGraph()}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, ScopeProject, created.Scope, "新建流程默认局部")

	// 别的项目看不到。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows", dirB, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Workflows []workflowSummary `json:"workflows"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Empty(t, list.Workflows)

	// 改成全局（PATCH 只带 scope，不动图）。
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, dirA, map[string]any{"scope": "global"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var patched workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &patched))
	require.Equal(t, ScopeGlobal, patched.Scope)
	require.Len(t, patched.Graph.Nodes, 3, "只改作用域不动图")

	// 现在另一个项目能看到、能读、能改。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows", dirB, nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Workflows, 1)
	require.Equal(t, ScopeGlobal, list.Workflows[0].Scope)

	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID, dirB, nil))
	require.Equal(t, http.StatusOK, w.Code)
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, dirB, map[string]any{"name": "改名后"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 改回局部：归属落到当前项目（dirB），dirA 再也看不到。
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, dirB, map[string]any{"scope": "project"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows", dirA, nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Empty(t, list.Workflows)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID, dirB, nil))
	require.Equal(t, http.StatusOK, w.Code)

	// 新建时直接指定全局。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", dirA, map[string]any{"name": "G", "graph": workflowGraph(), "scope": "global"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var globalDetail workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &globalDetail))
	require.Equal(t, ScopeGlobal, globalDetail.Scope)

	// 非法作用域 400。
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, dirB, map[string]any{"scope": "everywhere"}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", dirA, map[string]any{"name": "X", "graph": workflowGraph(), "scope": "everywhere"}))
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRoutes_RunsListAndDetail(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	projectID, err := projectIDFor(t, project)
	require.NoError(t, err)

	run := &Run{
		ID: "wfr_1", WorkflowID: "wf", WorkflowName: "评审", ProjectID: projectID,
		Snapshot: lineGraph("a", "b").normalized(), Status: RunSucceeded,
		SessionID: "sess_1", Trigger: TriggerManual, TotalNodes: 2, DoneNodes: 2,
	}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{
		RunID: "wfr_1", NodeID: "a", NodeName: "方案", NodeType: "agent", SessionID: "node_sess_1", Status: NodeSucceeded,
	}))

	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 列表：按 sessionId 过滤（前端会话行用）。
	w := r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs?sessionId=sess_1", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list struct {
		Runs []runSummary `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Runs, 1)
	require.Equal(t, "wfr_1", list.Runs[0].ID)

	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs?sessionId=other", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Empty(t, list.Runs)

	// 详情：节点字段是 camelCase，nodeName / sessionId 必须有。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/wfr_1", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	nodes, ok := detail["nodes"].([]any)
	require.True(t, ok)
	require.Len(t, nodes, 1)
	nodeMap := nodes[0].(map[string]any)
	require.Equal(t, "a", nodeMap["nodeId"])
	require.Equal(t, "方案", nodeMap["nodeName"])
	require.Equal(t, "node_sess_1", nodeMap["sessionId"])
	require.Equal(t, "succeeded", nodeMap["status"])
	_, hasPascal := nodeMap["SessionID"]
	require.False(t, hasPascal, "不能出现 PascalCase 字段")

	// 跨项目访问被拒。
	other := newProjectDir(t)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/wfr_1", other, nil))
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestRoutes_RunRequiresConfig(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 空提示词的 agent 节点：能保存（结构合法），但运行前检查应报配置缺失。
	g := Graph{Version: 1, Nodes: []Node{{ID: "a", Type: NodeTypeAgent, Name: "a", AgentID: "claude"}}}
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{"name": "空", "graph": g.normalized()}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/check", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var chk struct {
		Issues   []Issue `json:"issues"`
		Runnable bool    `json:"runnable"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &chk))
	require.False(t, chk.Runnable)
	require.NotEmpty(t, chk.Issues)

	// 运行被拦（400 + details）。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID+"/run", project, map[string]any{}))
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// projectIDFor 建项目行并返回 id（httpx.RequireProject 走 cookie，不建行也能读，
// 但 workflow 的 project_id 来自 ProjectIDForPath，所以这里显式建）。
func projectIDFor(t *testing.T, dir string) (int64, error) {
	t.Helper()
	_, err := writeExec(`INSERT INTO projects (path, name) VALUES (?, ?)`, dir, "p")
	if err != nil {
		return 0, err
	}
	var id int64
	err = readDB().QueryRow(`SELECT id FROM projects WHERE path = ?`, dir).Scan(&id)
	return id, err
}

func TestRoutes_WorkflowSnapshotsGroupedByContent(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	projectID, err := projectIDFor(t, project)
	require.NoError(t, err)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "评审", "graph": workflowGraph(),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	// 同一张图跑两次（一次失败一次成功）→ 列表里只算一个快照，下面挂两条运行。
	g1 := workflowGraph()
	for _, run := range []*Run{
		{ID: "r1", WorkflowID: created.ID, ProjectID: projectID, Snapshot: g1, Status: RunPaused, SessionID: "s1", Trigger: TriggerManual, StartedAt: "2026-01-01 10:00:00"},
		{ID: "r2", WorkflowID: created.ID, ProjectID: projectID, Snapshot: g1, Status: RunSucceeded, SessionID: "s2", Trigger: TriggerCron, StartedAt: "2026-01-02 10:00:00"},
	} {
		require.NoError(t, insertRun(run))
	}
	// 改了一张图再跑一次 → 第二个快照（排在最前，最近用过）。
	g2 := lineGraph("a", "b", "c", "d").normalized()
	require.NoError(t, insertRun(&Run{
		ID: "r3", WorkflowID: created.ID, ProjectID: projectID, Snapshot: g2, Status: RunSucceeded,
		SessionID: "s3", Trigger: TriggerManual, StartedAt: "2026-01-03 10:00:00",
	}))

	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/snapshots", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Snapshots []workflowSnapshot `json:"snapshots"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Snapshots, 2, "同一份图只算一个快照")

	// 最近的排最前：g2（4 节点）在前，g1（3 节点）在后。
	latest := body.Snapshots[0]
	require.Equal(t, 4, latest.NodeCount)
	require.Equal(t, 1, latest.RunCount)
	require.Equal(t, "r3", latest.Runs[0].ID)
	require.Contains(t, latest.LastUsedAt, "2026-01-03")
	require.Len(t, latest.Graph.Nodes, 4, "快照要带整张图，只读页直接拿它渲染")

	grouped := body.Snapshots[1]
	require.Equal(t, 3, grouped.NodeCount)
	require.Equal(t, 2, grouped.RunCount)
	require.Equal(t, 2, grouped.EdgeCount)
	require.Equal(t, []string{"claude"}, grouped.Agents)
	// 运行按开始时间倒序：r2 在前。
	require.Equal(t, "r2", grouped.Runs[0].ID)
	require.Equal(t, "r1", grouped.Runs[1].ID)
	require.Contains(t, grouped.FirstUsedAt, "2026-01-01")
	require.Contains(t, grouped.LastUsedAt, "2026-01-02")
	require.NotEmpty(t, grouped.Key)

	// 没有运行的流程 → 空列表（不是 null）。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{"name": "空流程", "graph": workflowGraph()}))
	require.Equal(t, http.StatusOK, w.Code)
	var empty workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &empty))
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+empty.ID+"/snapshots", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"snapshots":[]`)

	// 别的项目读不到（与流程详情同一口径）。
	other := newProjectDir(t)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/snapshots", other, nil))
	require.Equal(t, http.StatusForbidden, w.Code)

	// 方法限制。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID+"/snapshots", project, map[string]any{}))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestRoutes_CreateFillsBlankCoordinates(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 模板新建时前端不再算坐标（全 0 提交），服务端保存时统一排版。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name":  "模板建的",
		"graph": lineGraph("a", "b"),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, layoutOriginY, created.Graph.Nodes[0].Y)
	require.Equal(t, layoutOriginY+layoutLayerGap, created.Graph.Nodes[1].Y)

	// 带了坐标（手动摆过 / 老流程保存）就原样保留，不重排。
	g := lineGraph("a", "b")
	g.Nodes[0].X, g.Nodes[0].Y = 500, 700
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name":  "手摆的",
		"graph": g,
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var kept workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &kept))
	require.Equal(t, float64(500), kept.Graph.Nodes[0].X)
	require.Equal(t, float64(700), kept.Graph.Nodes[0].Y)
}

func TestRoutes_RelayoutEndpointComputesWithoutSaving(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 先建一个流程，再把「画布上拖乱了的图」发给排版接口。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name":  "排版",
		"graph": lineGraph("a", "b"),
	}))
	require.Equal(t, http.StatusOK, w.Code)
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	scrambled := lineGraph("a", "b")
	scrambled.Nodes[0].X, scrambled.Nodes[0].Y = 900, 900
	scrambled.Nodes[1].X, scrambled.Nodes[1].Y = 100, 100
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID+"/layout", project, map[string]any{
		"graph": scrambled,
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out struct {
		Positions map[string]layoutPoint `json:"positions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Equal(t, layoutPoint{X: layoutOriginX, Y: layoutOriginY}, out.Positions["a"])
	require.Equal(t, layoutPoint{X: layoutOriginX, Y: layoutOriginY + layoutLayerGap}, out.Positions["b"])

	// 只算坐标不落库：存着的还是原来的图。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	var detail workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.NotEqual(t, 900, detail.Graph.Nodes[0].X)
	require.NotEqual(t, float64(100), detail.Graph.Nodes[1].Y)

	// 缺图 → 400。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID+"/layout", project, map[string]any{}))
	require.Equal(t, http.StatusBadRequest, w.Code)
}
