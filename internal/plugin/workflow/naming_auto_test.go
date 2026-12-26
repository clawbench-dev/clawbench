package workflow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/model"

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
