package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// coverage_routes_engine_test.go 覆盖 routes / appsync / engine 的剩余分支。

func rawReq(t *testing.T, target, projectPath string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader("{bad"))
	r.Header.Set("Content-Type", "application/json")
	if projectPath != "" {
		r.AddCookie(&http.Cookie{Name: model.ScopedCookieName("clawbench_project"), Value: url.QueryEscape(projectPath)})
	}
	return r
}

func TestRoutes_ValidationAndMethods(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 创建校验。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{"name": "  "}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{"name": "x"}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, rawReq(t, "/api/workflows", project))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 正常创建（带描述）。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "流", "description": "描述", "graph": agentGraph("a"),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Equal(t, "描述", created.Description)

	// 空 id / 未知子路径 / 方法限制。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/", project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/unknown", project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	// POST /check 现在接受请求体里的图（画布上未保存的修改）；空体算请求不合法。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID+"/check", project, nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/run", project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/"+created.ID+"/generate-name", project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID+"/generate-name", project, nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = r.serve(t, newReq(t, http.MethodPut, "/api/workflows", project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 更新校验与保留原图。
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, project, map[string]any{"name": " "}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	badStruct := Graph{
		Version: 1,
		Nodes:   []Node{{ID: "a", Type: NodeTypeAgent, Name: "a", AgentID: "claude", Prompt: "p"}},
		Edges:   []Edge{{ID: "e1", From: "a", To: "missing"}},
	}
	w = r.serve(t, newReq(t, http.MethodPut, "/api/workflows/"+created.ID, project, map[string]any{
		"name": "坏图", "graph": badStruct,
	}))
	// 结构错误也能保存（半成品），但响应里 issues 非空。
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var savedBad workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &savedBad))
	require.NotEmpty(t, savedBad.Issues, "悬空边的图保存后应带 issues")
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+created.ID, project, map[string]any{"description": "新描述"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Equal(t, "新描述", updated.Description)
	require.Equal(t, 1, updated.NodeCount)
	w = r.serve(t, newReq(t, http.MethodPut, "/api/workflows/"+created.ID, project, map[string]any{"name": "改名"}))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Equal(t, "改名", updated.Name)
	require.Equal(t, 1, updated.NodeCount, "PUT 不带图时保留原图")

	// 删除 + 再删 404。
	w = r.serve(t, newReq(t, http.MethodDelete, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	w = r.serve(t, newReq(t, http.MethodDelete, "/api/workflows/"+created.ID, project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestRoutes_RunActions(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_run", ProjectID: projectID, Name: "运行", Graph: withHandoffConfirm(agentGraph("a", "b"), "a")}))
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 请求体非法。
	w := r.serve(t, rawReq(t, "/api/workflows/wf_run/run", project))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 正常运行：手动运行默认交互式，开着「交接前问我」的节点 a 交出交接卡后停在这里。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/wf_run/run", project, map[string]any{"input": "开始"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var started struct {
		RunID     string `json:"runId"`
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &started))
	require.NotEmpty(t, started.RunID)
	// 手动运行默认交互式：开着「交接前问我」的节点 a 交出交接卡后停在这里。
	done := waitRunSettled(t, started.RunID)
	require.Equal(t, RunPaused, done.Status, "error=%s", done.Error)

	// 切成无人值守 → 接着把这一步提交出去就跑完了。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/unattended", project, map[string]any{"enabled": true}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/cancel", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	done = waitRunSettled(t, started.RunID)
	require.Equal(t, RunCancelled, done.Status, "error=%s", done.Error)

	// 停在等待态的运行切无人值守：状态仍是等待（切模式不改已在等的这一步）。
	waitRun := &Run{
		ID: "r_route_unattended", WorkflowID: "wf_run", Snapshot: agentGraph("a", "b"), Status: RunPaused,
		ProjectID: projectID, SessionID: "s_route_unattended", TotalNodes: 2,
	}
	waitRun.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(waitRun))
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+waitRun.ID+"/unattended", project, map[string]any{"enabled": true}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+waitRun.ID+"/cancel", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	done = waitRunSettled(t, waitRun.ID)
	require.Equal(t, RunCancelled, done.Status, "error=%s", done.Error)

	// 列表过滤与错误方法。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs?workflowId=wf_run&sessionId="+started.SessionID+"&status=succeeded,failed", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs", project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 详情 / 方法限制 / 空 id。
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/", project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID, project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/"+started.RunID+"/cancel", project, nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflow-runs/"+started.RunID, project, nil))
	require.Equal(t, http.StatusOK, w.Code)

	// 已取消的运行停着能继续：再取消 / 再暂停是空操作，继续会把它接着跑完。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/cancel", project, nil))
	require.Equal(t, http.StatusOK, w.Code, "已取消再取消是空操作")
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/pause", project, nil))
	require.Equal(t, http.StatusOK, w.Code, "已取消再暂停是空操作")
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/resume", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	done = waitRunSettled(t, started.RunID)
	require.Equal(t, RunSucceeded, done.Status, "已取消的运行继续后能跑完，error=%s", done.Error)

	// 已完成的运行（唯一的终态）：动作都报错。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/cancel", project, nil))
	require.Equal(t, http.StatusConflict, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/pause", project, nil))
	require.Equal(t, http.StatusConflict, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/resume", project, nil))
	require.Equal(t, http.StatusConflict, w.Code)
	w = r.serve(t, rawReq(t, "/api/workflow-runs/"+started.RunID+"/answer", project))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/answer", project, map[string]any{"nodeId": "a", "answer": "x"}))
	require.Equal(t, http.StatusConflict, w.Code)
	w = r.serve(t, rawReq(t, "/api/workflow-runs/"+started.RunID+"/nodes/ghost/chat", project))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/nodes/ghost/chat", project, map[string]any{"message": ""}))
	require.Equal(t, http.StatusBadRequest, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/nodes/ghost/chat", project, map[string]any{"message": "hi"}))
	require.Equal(t, http.StatusConflict, w.Code)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+started.RunID+"/bogus", project, nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	// 暂停 → 继续。
	pausedRun := &Run{
		ID: "r_route_pause", WorkflowID: "wf_run", Snapshot: agentGraph("a"), Status: RunRunning,
		ProjectID: projectID, SessionID: "s_route_pause", TotalNodes: 1, Unattended: true,
	}
	require.NoError(t, insertRun(pausedRun))
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+pausedRun.ID+"/pause", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	got, _ := getRun(pausedRun.ID)
	require.Equal(t, RunPaused, got.Status)
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+pausedRun.ID+"/resume", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	done = waitRunSettled(t, pausedRun.ID)
	require.Equal(t, RunSucceeded, done.Status)

	// 取消。
	cancelRun := &Run{
		ID: "r_route_cancel", WorkflowID: "wf_run", Snapshot: agentGraph("a"), Status: RunRunning,
		ProjectID: projectID, SessionID: "s_route_cancel", TotalNodes: 1,
	}
	require.NoError(t, insertRun(cancelRun))
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+cancelRun.ID+"/cancel", project, nil))
	require.Equal(t, http.StatusOK, w.Code)
	got, _ = getRun(cancelRun.ID)
	require.Equal(t, RunCancelled, got.Status)

	// 回答问题 → 继续跑完。
	answerRun := &Run{
		ID: "r_route_answer", WorkflowID: "wf_run", Snapshot: agentGraph("a"), Status: RunPaused,
		ProjectID: projectID, SessionID: "s_route_answer", TotalNodes: 1, Unattended: true,
	}
	answerRun.State.NodeStatuses = map[string]NodeStatus{"a": NodePaused}
	require.NoError(t, insertRun(answerRun))
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+answerRun.ID+"/answer", project, map[string]any{"nodeId": "a", "answer": "好了"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	done = waitRunSettled(t, answerRun.ID)
	require.Equal(t, RunSucceeded, done.Status)

	// 取消运行（终态不能再取消，前面已断言）。
	abortRun := &Run{
		ID: "r_route_abort", WorkflowID: "wf_run", Snapshot: handoffGraph(), Status: RunPaused,
		ProjectID: projectID, SessionID: "s_route_abort", TotalNodes: 3,
	}
	abortRun.State.NodeStatuses = map[string]NodeStatus{"s": NodeSucceeded, "a": NodePaused, "b": NodePending}
	require.NoError(t, insertRun(abortRun))
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+abortRun.ID+"/cancel", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got, _ = getRun(abortRun.ID)
	require.Equal(t, RunCancelled, got.Status)
}

func TestRoutes_NodeIDParsersAndErrors(t *testing.T) {
	for _, tc := range []struct {
		sub  string
		id   string
		ok   bool
		chat bool
	}{
		{"nodes/a/chat", "a", true, true},
		{"nodes//chat", "", false, false},
		{"nodes/a/other", "", false, false},
		{"other", "", false, false},
	} {
		gotChat, okChat := nodeChatID(tc.sub)
		require.Equal(t, tc.ok && tc.chat, okChat, "chat %q", tc.sub)
		if okChat {
			require.Equal(t, tc.id, gotChat)
		}
	}

	// writeWorkflowError 的各类错误形状。
	rec := httptest.NewRecorder()
	writeWorkflowError(rec, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code)

	rec = httptest.NewRecorder()
	writeWorkflowError(rec, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), &GraphError{})
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "details")

	rec = httptest.NewRecorder()
	writeWorkflowError(rec, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), errNotFound)
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec = httptest.NewRecorder()
	writeWorkflowError(rec, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), context.Canceled)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "context canceled")
}

func TestAppSync_ErrorBranches(t *testing.T) {
	// 数据库未就绪 / nil 注册表：静默跳过。
	oldRead := dbHooks.read
	dbHooks.read = func() dbReader { return nil }
	require.False(t, dbReady())
	require.NoError(t, SyncApps(&apphost.Registry{}))
	require.NoError(t, SyncApp(&apphost.Registry{}, "x"))
	require.NoError(t, DeleteForApp("x"))
	dbHooks.read = oldRead

	useFixtureDB(t)
	require.NoError(t, SyncApps(nil))
	require.NoError(t, SyncApp(nil, "x"))
	require.NoError(t, DeleteForApp(""))
	require.NoError(t, DeleteForApp("unknown"))

	// 清单里没声明的应用：走 DeleteForApp。
	reg := writeApp(t, t.TempDir(), "demo-app", appWorkflowJSON)
	require.NoError(t, SyncApp(reg, "no-such-app"))

	// 文件缺失：先加载有效清单，再删掉文件。
	appsDir := t.TempDir()
	regFile := writeApp(t, appsDir, "demo-app", appWorkflowJSON)
	wfPath := filepath.Join(appsDir, "demo-app", "workflows", "weekly.json")
	require.NoError(t, os.Remove(wfPath))
	err := SyncApp(regFile, "demo-app")
	require.Error(t, err)
	require.Contains(t, err.Error(), "file:")

	// 文件过大（> 256KB）。
	require.NoError(t, os.WriteFile(wfPath, []byte(`{"version":1,"nodes":[],"edges":[]}`), 0o644))
	big := `{"version":1,"nodes":[{"id":"a","type":"script","script":"` + strings.Repeat("x", apphost.MaxAppWorkflowBytes+10) + `"}],"edges":[]}`
	require.NoError(t, os.WriteFile(wfPath, []byte(big), 0o644))
	err = SyncApp(regFile, "demo-app")
	require.Error(t, err)
	require.Contains(t, err.Error(), "larger than 256KB")

	// 非法 JSON。
	require.NoError(t, os.WriteFile(wfPath, []byte("not json"), 0o644))
	err = SyncApp(regFile, "demo-app")
	require.Error(t, err)
	require.Contains(t, err.Error(), "app demo-app workflow weekly")

	// 结构不合法（空图）。
	require.NoError(t, os.WriteFile(wfPath, []byte(`{"version":1,"nodes":[],"edges":[]}`), 0o644))
	err = SyncApp(regFile, "demo-app")
	require.Error(t, err)
	require.Contains(t, err.Error(), "app demo-app workflow weekly")

	// SyncApps 传播错误。
	err = SyncApps(regFile)
	require.Error(t, err)
}

func TestEngine_BindStateAndLaunchFailures(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_bind", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, TotalNodes: 1}
	require.NoError(t, insertRun(run))
	e := newEngine(run, "/tmp", "sess")
	other := RunState{}
	other.ensure()
	other.NodeStatuses["a"] = NodeSucceeded
	e.state = &other
	state := e.bindState(run)
	require.Equal(t, NodeSucceeded, state.NodeStatuses["a"])
	require.Equal(t, NodeSucceeded, run.State.NodeStatuses["a"])

	// 写节点记录失败（表不存在）：launch 直接产出一个失败结局的 job。
	failRun := &Run{ID: "r_launch_fail", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning, TotalNodes: 1}
	require.NoError(t, insertRun(failRun))
	_, err := writeExec(`DROP TABLE workflow_run_nodes`)
	require.NoError(t, err)
	exec := &fakeExec{results: map[string]nodeOutcome{}}
	e2 := newFakeEngine(t, failRun, exec)
	e2.jobs = make(chan nodeJob, 1)
	e2.launch(context.Background(), failRun, &failRun.State, "a")
	job := <-e2.jobs
	require.True(t, job.finished)
	require.Equal(t, NodePaused, job.out.Status)
	require.Contains(t, job.out.Error, reasonRecordFailed)

	// 变量引用不存在的节点：节点直接失败。
	useFixtureDB(t)
	badGraph := Graph{Version: 1, Nodes: []Node{{
		ID: "a", Type: NodeTypeAgent, Name: "a", AgentID: "claude", Prompt: "{{step:ghost}}",
	}}}.normalized()
	run2 := &Run{ID: "r_prompt", WorkflowID: "wf", Snapshot: badGraph, Status: RunRunning, TotalNodes: 1}
	require.NoError(t, insertRun(run2))
	exec2 := &fakeExec{results: map[string]nodeOutcome{}}
	e3 := newFakeEngine(t, run2, exec2)
	e3.jobs = make(chan nodeJob, 1)
	e3.launch(context.Background(), run2, &run2.State, "a")
	job = <-e3.jobs
	require.True(t, job.finished)
	require.Equal(t, NodePaused, job.out.Status)
	require.Contains(t, job.out.Error, "ghost")
	require.Empty(t, exec2.called(), "提示词变量解析失败时不应执行节点")
}

func TestEngine_WriteBackAndDrainRunning(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_drain", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run))
	e := newFakeEngine(t, run, &fakeExec{})
	state := &run.State
	state.ensure()

	// 写回被条件 UPDATE 拦住（记录不存在）。
	job := nodeJob{n: node("a"), iter: 0, row: &RunNode{ID: "missing", ExecSeq: 99}, out: nodeOutcome{Status: NodeSucceeded}}
	require.False(t, e.writeBack(run, state, job))

	// aborted：记下被中止节点并落 paused。
	e.jobs = make(chan nodeJob, 2)
	e.running = map[string]*RunNode{"a": {ID: "x"}}
	e.aborted = true
	e.jobs <- nodeJob{n: node("a"), iter: 0, row: &RunNode{ID: "x"}, out: nodeOutcome{Status: NodeSucceeded}}
	e.drainRunning(run, state)
	require.Equal(t, []string{"a"}, e.abortedNodes)
	require.Equal(t, NodePaused, state.NodeStatuses["a"])

	// 非 aborted 且 finished：走 finishNode。
	run2 := &Run{ID: "r_drain2", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run2))
	e2 := newFakeEngine(t, run2, &fakeExec{})
	state2 := &run2.State
	state2.ensure()
	e2.jobs = make(chan nodeJob, 1)
	e2.running = map[string]*RunNode{"a": {ID: "y"}}
	e2.jobs <- nodeJob{n: node("a"), iter: 0, row: &RunNode{ID: "y"}, finished: true, out: nodeOutcome{Status: NodeSucceeded}}
	e2.drainRunning(run2, state2)
	require.Equal(t, NodeSucceeded, state2.NodeStatuses["a"])

	// 非 aborted 但 writeBack 被拦住：continue，不更新账本。
	run3 := &Run{ID: "r_drain3", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run3))
	e3 := newFakeEngine(t, run3, &fakeExec{})
	state3 := &run3.State
	state3.ensure()
	e3.jobs = make(chan nodeJob, 1)
	e3.running = map[string]*RunNode{"a": {ID: "z"}}
	state3.NodeStatuses["a"] = NodePending
	e3.jobs <- nodeJob{n: node("a"), iter: 0, row: &RunNode{ID: "missing", ExecSeq: 99}, out: nodeOutcome{Status: NodeSucceeded}}
	e3.drainRunning(run3, state3)
	require.Equal(t, NodePending, state3.NodeStatuses["a"])

	// 收尾阶段才出现终态结论（回边超限）：记进 terminal。
	loop := Graph{Version: 1, Nodes: []Node{node("a")}}
	loop.Edges = []Edge{{ID: "e_loop", From: "a", To: "a", MaxLoops: 1}}
	loop = loop.normalized()
	run4 := &Run{ID: "r_drain4", WorkflowID: "wf", Snapshot: loop, Status: RunRunning}
	run4.State.ensure()
	run4.State.EdgeCounts = map[string]int{"e_loop": 1}
	require.NoError(t, insertRun(run4))
	e4 := newFakeEngine(t, run4, &fakeExec{})
	state4 := &run4.State
	state4.ensure()
	e4.jobs = make(chan nodeJob, 1)
	e4.running = map[string]*RunNode{"a": {ID: "q"}}
	e4.jobs <- nodeJob{n: node("a"), iter: 0, row: &RunNode{ID: "q"}, finished: true, out: nodeOutcome{Status: NodeSucceeded, Handoff: &handoffInfo{Content: "ok"}}}
	e4.drainRunning(run4, state4)
	require.NotNil(t, e4.terminal)
	require.Equal(t, RunPaused, e4.terminal.status)
}

func TestEngine_StopResultStuckAndTryEnd(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_stop", WorkflowID: "wf", Snapshot: lineGraph("a", "b").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run))
	e := newFakeEngine(t, run, &fakeExec{})
	state := &run.State
	state.ensure()

	state.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodePending}
	require.Equal(t, RunPaused, e.stopResult(state).status)
	e.terminal = &runResult{status: RunSucceeded}
	state.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodeSucceeded}
	require.Equal(t, RunSucceeded, e.stopResult(state).status)
	e.terminal = nil
	require.Equal(t, RunSucceeded, e.stopResult(state).status)
	state.NodeStatuses = map[string]NodeStatus{"a": NodePending, "b": NodePending}
	require.Equal(t, RunPaused, e.stopResult(state).status)

	// stuckOnPending：把剩余 pending 标 skipped 后再判结束。
	state.NodeStatuses = map[string]NodeStatus{"a": NodePending, "b": NodePending}
	status, msg := e.stuckOnPending(state)
	require.Equal(t, RunSucceeded, status)
	require.Equal(t, "", msg)
	require.Equal(t, NodeSkipped, state.NodeStatuses["a"])

	// tryEnd：未结束 → false；有 paused 节点 → RunPaused；全部结束 → RunSucceeded。
	state.NodeStatuses = map[string]NodeStatus{"a": NodePending, "b": NodeSucceeded}
	_, end := e.tryEnd(state)
	require.False(t, end)

	state.NodeStatuses = map[string]NodeStatus{"a": NodePaused, "b": NodeSucceeded}
	res, end := e.tryEnd(state)
	require.True(t, end)
	require.Equal(t, RunPaused, res.status)
	require.Equal(t, WaitReasonNode, res.waitReason)

	state.NodeStatuses = map[string]NodeStatus{"a": NodeSucceeded, "b": NodeSkipped}
	res, end = e.tryEnd(state)
	require.True(t, end)
	require.Equal(t, RunSucceeded, res.status)

	// 没有 paused、也没有就绪：pending 节点标跳过，整体按成功结束。
	useFixtureDB(t)
	run2 := &Run{ID: "r_end2", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run2))
	e2 := newFakeEngine(t, run2, &fakeExec{})
	s2 := &run2.State
	s2.ensure()
	s2.NodeStatuses = map[string]NodeStatus{"a": NodePending}
	status2, msg2 := e2.stuckOnPending(s2)
	require.Equal(t, RunSucceeded, status2)
	require.Equal(t, "", msg2)

	// finishEngineRun 终态写 finished_at；非终态不写。
	finRun := &Run{ID: "r_finish_engine", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning}
	require.NoError(t, insertRun(finRun))
	finishEngineRun(finRun, runResult{status: RunCancelled, errMsg: "取消"})
	got, _ := getRun(finRun.ID)
	require.Equal(t, RunCancelled, got.Status)
	require.Equal(t, "取消", got.Error)
	require.NotEmpty(t, got.FinishedAt)

	waitRun := &Run{ID: "r_finish_wait", WorkflowID: "wf", Snapshot: agentGraph("a"), Status: RunRunning}
	require.NoError(t, insertRun(waitRun))
	finishEngineRun(waitRun, runResult{status: RunPaused})
	got, _ = getRun(waitRun.ID)
	require.Equal(t, RunPaused, got.Status)
	require.Empty(t, got.FinishedAt, "已暂停不是终态，不写 finished_at")
}

func TestEngine_StartNodeRowPrevAndTouchSession(t *testing.T) {
	useFixtureDB(t)
	run := &Run{ID: "r_row", WorkflowID: "wf", Snapshot: lineGraph("a").normalized(), Status: RunRunning}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", Iteration: 0, ExecSeq: 2, Status: NodePaused}))
	run.State.ensure()
	e := newEngine(run, "/tmp", "sess")
	row, err := e.startNodeRow(node("a"), 0, &run.State)
	require.NoError(t, err)
	require.Equal(t, 3, row.ExecSeq)
	require.Equal(t, NodeRunning, run.State.NodeStatuses["a"])

	// chat_sessions 不存在时 touchSession 只告警。
	touchSession("missing-session")
}

// 手动运行不再有「待开始」：不带输入调 /run 也直接开跑，初始输入由前端
// 在点「运行」时的弹窗里填好一起带进来。
func TestRoutes_RunStartsImmediatelyWithoutInput(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_input", ProjectID: projectID, Name: "输入", Graph: withHandoffConfirm(agentGraph("a", "b"), "a")}))
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 不带输入：照样直接开跑，输入为空。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows/wf_input/run", project, map[string]any{}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created struct {
		RunID     string `json:"runId"`
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.RunID)
	done := waitRunSettled(t, created.RunID)
	require.Equal(t, RunPaused, done.Status, "error=%s", done.Error)
	require.Empty(t, done.Input)

	// 带输入：输入记进 workflow_runs.input。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows/wf_input/run", project, map[string]any{"input": "写一份周报"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var second struct {
		RunID string `json:"runId"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &second))
	done = waitRunSettled(t, second.RunID)
	require.Equal(t, RunPaused, done.Status, "error=%s", done.Error)
	require.Equal(t, "写一份周报", done.Input)

	// 待开始状态已删：旧的 POST /api/workflow-runs/{id}/start 不再存在。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflow-runs/"+created.RunID+"/start", project, map[string]any{"input": "再来"}))
	require.Equal(t, http.StatusNotFound, w.Code)
}

// 列表与详情带 usesInput：前端据此决定点「运行」要不要弹初始输入框。
func TestRoutes_WorkflowUsesInputFlag(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	withInput := agentGraph("a")
	withInput.Nodes[0].Prompt = "做一件事 {{input}}"
	noInput := agentGraph("a")
	noInput.Nodes[0].Prompt = "做一件事"
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_uses", ProjectID: projectID, Name: "用了", Graph: withInput}))
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_no_uses", ProjectID: projectID, Name: "没用", Graph: noInput}))
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	w := r.serve(t, newReq(t, http.MethodGet, "/api/workflows", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list struct {
		Workflows []struct {
			ID        string `json:"id"`
			UsesInput bool   `json:"usesInput"`
		} `json:"workflows"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	flags := map[string]bool{}
	for _, wf := range list.Workflows {
		flags[wf.ID] = wf.UsesInput
	}
	require.True(t, flags["wf_uses"])
	require.False(t, flags["wf_no_uses"])

	w = r.serve(t, newReq(t, http.MethodGet, "/api/workflows/wf_uses", project, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var detail struct {
		UsesInput bool `json:"usesInput"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.True(t, detail.UsesInput)
}

// graphUsesInput：任意节点用到 {{input}}（含带空格的写法）就算用到。
func TestGraphUsesInput(t *testing.T) {
	mk := func(prompts ...string) Graph {
		g := agentGraph("a")
		g.Nodes = nil
		for i, p := range prompts {
			g.Nodes = append(g.Nodes, Node{ID: string(rune('a' + i)), Type: NodeTypeAgent, Name: p, Prompt: p})
		}
		return g
	}
	require.False(t, graphUsesInput(mk("做一件事", "再收个尾")))
	require.True(t, graphUsesInput(mk("做一件事", "参考 {{input}} 收尾")), "入口节点没用、后面的节点用了也算")
	require.True(t, graphUsesInput(mk("参考 {{ input }} 做", "再收个尾")))
}

// 带输入调 /run 的调用方（脚本 / 旧客户端）照旧直接开始。
func TestRoutes_RunWithInputStartsImmediately(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, insertWorkflow(&Workflow{ID: "wf_direct", ProjectID: projectID, Name: "直跑", Graph: agentGraph("a")}))
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows/wf_direct/run", project, map[string]any{"input": "直接开始"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var started struct {
		RunID string `json:"runId"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &started))
	done := waitRunSettled(t, started.RunID)
	require.Equal(t, RunSucceeded, done.Status, "error=%s", done.Error)
}
