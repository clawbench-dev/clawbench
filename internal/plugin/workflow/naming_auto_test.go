package workflow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// 自动改名：流程名来源等级（name_source）、第一次带输入的运行才触发、
// 原子守卫不覆盖已定名的流程。

func TestCreateWorkflow_NameSource(t *testing.T) {
	useRouteFixtureDB(t)
	project := newProjectDir(t)
	r := newRouter()
	MountWorkflowRoutes(r.mount())

	// 新建不传 nameSource（模板 / AI / MCP 建流程）：都只是占位名，第一次带输入
	// 的运行可以按输入自动改名。
	w := r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "流程 1", "graph": workflowGraph(),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tmpl workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tmpl))
	wf, err := getWorkflow(tmpl.ID)
	require.NoError(t, err)
	require.Equal(t, WorkflowNameSourcePlaceholder, wf.NameSource)

	// AI / MCP 建流程时带的名字也一样是占位（用户还没用输入说过要做什么）。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "网文创作样例（并行）", "graph": workflowGraph(),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var aiMade workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &aiMade))
	wf, err = getWorkflow(aiMade.ID)
	require.NoError(t, err)
	require.Equal(t, WorkflowNameSourcePlaceholder, wf.NameSource)

	// 明确说 custom（复制出来的副本）：锁定，自动改名不碰。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "我的流 副本", "graph": workflowGraph(), "nameSource": "custom",
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var copyWf workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &copyWf))
	wf, err = getWorkflow(copyWf.ID)
	require.NoError(t, err)
	require.Equal(t, WorkflowNameSourceCustom, wf.NameSource)

	// 更新时改名字 → 变成 custom（占位流程被用户手动改名后不再自动改）。
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+tmpl.ID, project, map[string]any{
		"name": "我自己的名字",
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	wf, err = getWorkflow(tmpl.ID)
	require.NoError(t, err)
	require.Equal(t, "我自己的名字", wf.Name)
	require.Equal(t, WorkflowNameSourceCustom, wf.NameSource)

	// 只改描述、名字没变：来源等级保持不动。
	w = r.serve(t, newReq(t, http.MethodPost, "/api/workflows", project, map[string]any{
		"name": "流程 2", "graph": workflowGraph(),
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var keep workflowDetail
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &keep))
	w = r.serve(t, newReq(t, http.MethodPatch, "/api/workflows/"+keep.ID, project, map[string]any{
		"description": "改了描述", "name": "流程 2",
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	wf, err = getWorkflow(keep.ID)
	require.NoError(t, err)
	require.Equal(t, WorkflowNameSourcePlaceholder, wf.NameSource, "名字没变就不算手动改名")
}

func TestSetWorkflowNameAutoIfNotCustom(t *testing.T) {
	useFixtureDB(t)

	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_ph", ProjectID: 1, Name: "流程 1", Graph: lineGraph("a").normalized(),
		NameSource: WorkflowNameSourcePlaceholder,
	}))
	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_cu", ProjectID: 1, Name: "我的流", Graph: lineGraph("a").normalized(),
		NameSource: WorkflowNameSourceCustom,
	}))

	applied, err := setWorkflowNameAutoIfNotCustom("wf_ph", "周报整理")
	require.NoError(t, err)
	require.True(t, applied)
	got, err := getWorkflow("wf_ph")
	require.NoError(t, err)
	require.Equal(t, "周报整理", got.Name)
	require.Equal(t, WorkflowNameSourceAuto, got.NameSource)

	// 已经是 auto 的名字：第二次运行不再改。
	applied, err = setWorkflowNameAutoIfNotCustom("wf_ph", "另一个名字")
	require.NoError(t, err)
	require.False(t, applied)
	got, err = getWorkflow("wf_ph")
	require.NoError(t, err)
	require.Equal(t, "周报整理", got.Name)

	// custom 的流程：永不覆盖。
	applied, err = setWorkflowNameAutoIfNotCustom("wf_cu", "AI 起的名")
	require.NoError(t, err)
	require.False(t, applied)
	got, err = getWorkflow("wf_cu")
	require.NoError(t, err)
	require.Equal(t, "我的流", got.Name)
}

func TestAutoRenameWorkflow_AppliesTitleAndBroadcasts(t *testing.T) {
	useFixtureDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"周报整理"}}]}`))
	}))
	defer srv.Close()

	oldCfg := model.ConfigInstance
	oldEnabled := model.ChatAutoRenameEnabled
	t.Cleanup(func() {
		model.ConfigInstance = oldCfg
		model.ChatAutoRenameEnabled = oldEnabled
		model.ReplaceProviders(nil)
	})
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ChatAutoRenameEnabled = true

	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_auto", ProjectID: 1, Name: "流程 1", Graph: lineGraph("a").normalized(),
		NameSource: WorkflowNameSourcePlaceholder,
	}))

	autoRenameWorkflow("wf_auto", "帮我把这周的周报整理成三条要点")

	got, err := getWorkflow("wf_auto")
	require.NoError(t, err)
	require.Equal(t, "周报整理", got.Name)
	require.Equal(t, WorkflowNameSourceAuto, got.NameSource)
}

func TestScheduleAutoRenameAfterFirstRun_Gates(t *testing.T) {
	// 名字来源不是占位、应用自带、空输入：都不应触发（这里用「不会改库」验证）。
	useFixtureDB(t)
	model.ChatAutoRenameEnabled = false // 关掉开关，任何触发都会是空操作
	old := model.ChatAutoRenameEnabled
	t.Cleanup(func() { model.ChatAutoRenameEnabled = old })

	for _, wf := range []*Workflow{
		{ID: "wf_a", Name: "流程 1", NameSource: WorkflowNameSourcePlaceholder},
		{ID: "wf_b", Name: "周报", NameSource: WorkflowNameSourceCustom},
		{ID: "wf_c", Name: "流程 2", NameSource: WorkflowNameSourceAuto},
		{ID: "wf_d", Name: "应用流", NameSource: WorkflowNameSourcePlaceholder, SourceApp: "app1"},
	} {
		require.NoError(t, insertWorkflow(wf))
		ScheduleAutoRenameAfterFirstRun(wf, "做周报")
		got, err := getWorkflow(wf.ID)
		require.NoError(t, err)
		require.Equal(t, wf.Name, got.Name, "开关关掉时名字不变：%s", wf.ID)
	}
	ScheduleAutoRenameAfterFirstRun(nil, "做周报")
	ScheduleAutoRenameAfterFirstRun(&Workflow{ID: "wf_a", NameSource: WorkflowNameSourcePlaceholder}, "   ")
}

// 手动运行先停在 pending，初始输入是在 /start（StartRunWithInput）时才拿到的：
// 自动改名必须在这条主路径上触发。
func TestStartRunWithInput_AutoRenamesPlaceholderWorkflow(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"周报整理"}}]}`))
	}))
	defer srv.Close()

	oldCfg := model.ConfigInstance
	oldEnabled := model.ChatAutoRenameEnabled
	t.Cleanup(func() {
		model.ConfigInstance = oldCfg
		model.ChatAutoRenameEnabled = oldEnabled
		model.ReplaceProviders(nil)
	})
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ChatAutoRenameEnabled = true

	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_pending_auto", ProjectID: projectID, Name: "流程 1",
		Graph: agentGraph("a"), NameSource: WorkflowNameSourcePlaceholder,
	}))

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_pending_auto"})
	require.NoError(t, err)
	require.Equal(t, RunPending, run.Status)
	require.NoError(t, StartRunWithInput(run.ID, "帮我把这周的周报整理成三条要点"))
	waitRunSettled(t, run.ID)

	// 自动改名在后台协程里：轮询等它写回。
	deadline := time.Now().Add(5 * time.Second)
	var got *Workflow
	for time.Now().Before(deadline) {
		got, err = getWorkflow("wf_pending_auto")
		require.NoError(t, err)
		if got != nil && got.Name == "周报整理" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.Equal(t, "周报整理", got.Name)
	require.Equal(t, WorkflowNameSourceAuto, got.NameSource)

	// 运行会话（就是流程名，重名才加序号）与节点会话（「流程名 · 节点名」）的
	// 标题一起换成新流程名——否则会话列表里看到的还是旧名，像没改名。
	// 名字先落库、会话标题紧随其后（同一后台协程），轮询等它跟上。
	var runTitle, nodeTitle string
	for time.Now().Before(deadline) {
		require.NoError(t, store.ReadDB().QueryRow(`SELECT title FROM chat_sessions WHERE id = ?`, run.SessionID).Scan(&runTitle))
		_ = store.ReadDB().QueryRow(
			`SELECT s.title FROM chat_sessions s JOIN workflow_run_nodes n ON n.session_id = s.id WHERE n.run_id = ? LIMIT 1`, run.ID,
		).Scan(&nodeTitle)
		if runTitle == "周报整理" && nodeTitle == "周报整理 · a" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.Equal(t, "周报整理", runTitle)
	require.Equal(t, "周报整理 · a", nodeTitle)

	// 第二次带输入的运行不再改名。
	run2, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_pending_auto"})
	require.NoError(t, err)
	require.NoError(t, StartRunWithInput(run2.ID, "另一个需求"))
	waitRunSettled(t, run2.ID)
	got, err = getWorkflow("wf_pending_auto")
	require.NoError(t, err)
	require.Equal(t, "周报整理", got.Name)
}

// 流程改名只动「以旧流程名 · 开头」的会话标题：用户手动改过的会话标题不碰。
func TestRenameWorkflowSessions_OnlyWorkflowPrefix(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	run := &Run{ID: "r_t", WorkflowID: "wf_t", ProjectID: projectID, Snapshot: lineGraph("a").normalized(),
		Status: RunSucceeded, SessionID: "sess_t", StartedAt: now()}
	require.NoError(t, insertRun(run))
	require.NoError(t, insertRunNode(&RunNode{ID: "n_t", RunID: "r_t", NodeID: "a", NodeName: "澄清", NodeType: "agent", Status: NodeSucceeded, SessionID: "sess_n", ExecSeq: 0}))

	insert := func(id, title string) {
		_, err := writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, ?, 'workflow', ?, 'workflow')`,
			id, projectID, title)
		require.NoError(t, err)
	}
	insert("sess_t", "流程 1")
	insert("sess_n", "流程 1 · 澄清")
	insert("sess_custom", "我自己起的名字") // 不在运行/节点会话里，不碰

	renameWorkflowSessions("wf_t", "流程 1", "周报整理")

	title := func(id string) string {
		var s string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT title FROM chat_sessions WHERE id = ?`, id).Scan(&s))
		return s
	}
	require.Equal(t, "周报整理", title("sess_t"))
	require.Equal(t, "周报整理 · 澄清", title("sess_n"))
	require.Equal(t, "我自己起的名字", title("sess_custom"))

	// 手动改过的运行会话标题（不再以旧流程名开头）不被覆盖。
	_, err = writeExec(`UPDATE chat_sessions SET title = '手改的标题' WHERE id = 'sess_t'`)
	require.NoError(t, err)
	renameWorkflowSessions("wf_t", "周报整理", "第三个名字")
	require.Equal(t, "手改的标题", title("sess_t"))
	require.Equal(t, "第三个名字 · 澄清", title("sess_n"))
}

// 运行会话标题就是流程名；改名后若和目标重名，按新名再排一次序号。
func TestRenameWorkflowSessions_DedupNumbering(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	insertSession := func(id, title string) {
		_, err := writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, ?, 'workflow', ?, 'workflow')`,
			id, projectID, title)
		require.NoError(t, err)
	}
	addRun := func(id, sessionID string) {
		require.NoError(t, insertRun(&Run{ID: id, WorkflowID: "wf_dup", ProjectID: projectID,
			Snapshot: lineGraph("a").normalized(), Status: RunSucceeded, SessionID: sessionID, StartedAt: now()}))
	}
	// 这条流程有两条同名运行会话「流程 1」和「流程 1 2」；另一条流程已经占用了「周报整理」。
	insertSession("s1", "流程 1")
	insertSession("s2", "流程 1 2")
	addRun("r1", "s1")
	addRun("r2", "s2")
	insertSession("other", "周报整理")
	require.NoError(t, insertRun(&Run{ID: "ro", WorkflowID: "wf_other", ProjectID: projectID,
		Snapshot: lineGraph("a").normalized(), Status: RunSucceeded, SessionID: "other", StartedAt: now()}))

	renameWorkflowSessions("wf_dup", "流程 1", "周报整理")

	title := func(id string) string {
		var s string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT title FROM chat_sessions WHERE id = ?`, id).Scan(&s))
		return s
	}
	// 第一条撞上别的流程的「周报整理」→ 排成「周报整理 2」；第二条紧跟其后「周报整理 3」。
	require.Equal(t, "周报整理 2", title("s1"))
	require.Equal(t, "周报整理 3", title("s2"))
	require.Equal(t, "周报整理", title("other"), "别的流程的会话不动")
}

// 老版本的「流程名 · 第 N 次」标题改名后不再带次数，撞名时按新名排序号。
func TestRenameWorkflowSessions_LegacyRunNumberSuffix(t *testing.T) {
	useWorkflowRunDB(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	insert := func(id, title string) {
		_, err := writeExec(`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES (?, ?, 'workflow', ?, 'workflow')`, id, projectID, title)
		require.NoError(t, err)
	}
	insert("s1", "流程 1 · 第 1 次")
	insert("s2", "流程 1 · 第 2 次")
	require.NoError(t, insertRun(&Run{ID: "r1", WorkflowID: "wf_legacy", ProjectID: projectID,
		Snapshot: lineGraph("a").normalized(), Status: RunSucceeded, SessionID: "s1", StartedAt: now()}))
	require.NoError(t, insertRun(&Run{ID: "r2", WorkflowID: "wf_legacy", ProjectID: projectID,
		Snapshot: lineGraph("a").normalized(), Status: RunSucceeded, SessionID: "s2", StartedAt: now()}))

	renameWorkflowSessions("wf_legacy", "流程 1", "周报整理")

	title := func(id string) string {
		var s string
		require.NoError(t, store.ReadDB().QueryRow(`SELECT title FROM chat_sessions WHERE id = ?`, id).Scan(&s))
		return s
	}
	require.Equal(t, "周报整理", title("s1"), "老标题的次数后缀去掉")
	require.Equal(t, "周报整理 2", title("s2"), "第二条撞名排成 2")
}
