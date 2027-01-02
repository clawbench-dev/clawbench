package workflow

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// 运行会话按用户填的输入自动起名（跟单聊会话同一套：本地先按输入文字起，
// AI 再覆盖）；**流程本身的名称不动**。

func TestRunSessionAutoTitleFromInput(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"落魄程序员都市重生爽文"}}]}`))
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
		ID: "wf_title", ProjectID: projectID, Name: "流程 1",
		Graph: agentGraph("a"),
	}))

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_title", Input: "写一篇都市重生题材的爽文，主角是落魄程序员"})
	require.NoError(t, err)
	// 刚建出来是占位标题（流程名）。
	require.Equal(t, "流程 1", titleForSession(t, run.SessionID))

	StartRun(run)
	waitRunSettled(t, run.ID)

	// AI 改名在后台协程：轮询等它写回运行会话标题。
	deadline := time.Now().Add(5 * time.Second)
	title := ""
	for time.Now().Before(deadline) {
		title = titleForSession(t, run.SessionID)
		if title == "落魄程序员都市重生爽文" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.Equal(t, "落魄程序员都市重生爽文", title)

	// 流程本身的名称没有被改。
	wf, err := getWorkflow("wf_title")
	require.NoError(t, err)
	require.Equal(t, "流程 1", wf.Name)
}

// 第二次带输入的运行不改已起好的运行会话标题；流程名同样不动。
func TestRunSessionTitle_SecondRunKeepsFirstTitle(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_title2", ProjectID: projectID, Name: "流程 2",
		Graph: agentGraph("a"),
	}))

	run1, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_title2", Input: "第一次的输入"})
	require.NoError(t, err)
	StartRun(run1)
	waitRunSettled(t, run1.ID)
	firstTitle := titleForSession(t, run1.SessionID)
	require.NotEqual(t, "流程 2", firstTitle, "本地标题按输入文字起，不再是流程名")

	run2, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_title2"})
	require.NoError(t, err)
	require.Equal(t, "流程 2", titleForSession(t, run2.SessionID), "第一条已改过名，第二条不撞名就用流程名")
	run2.Input = "第二次的输入"
	StartRun(run2)
	waitRunSettled(t, run2.ID)
	require.Equal(t, "第二次的输入", titleForSession(t, run2.SessionID))

	wf, err := getWorkflow("wf_title2")
	require.NoError(t, err)
	require.Equal(t, "流程 2", wf.Name, "流程名不被运行输入改")
}

// AI 改名关着时，运行会话的本地标题仍按用户填的输入起（不再靠往主会话写
// 一条用户消息来触发改名）。
func TestRunSessionLocalTitleFromInput(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	useFakeAgents(t)
	project := newProjectDir(t)
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)

	oldEnabled := model.ChatAutoRenameEnabled
	t.Cleanup(func() { model.ChatAutoRenameEnabled = oldEnabled })
	model.ChatAutoRenameEnabled = false

	require.NoError(t, insertWorkflow(&Workflow{
		ID: "wf_title_local", ProjectID: projectID, Name: "流程 本地",
		Graph: agentGraph("a"),
	}))

	run, err := CreateRun(StartParams{ProjectPath: project, WorkflowID: "wf_title_local", Input: "把周报整理成一页要点"})
	require.NoError(t, err)
	require.Equal(t, "流程 本地", titleForSession(t, run.SessionID), "建出来先是流程名")

	StartRun(run)
	waitRunSettled(t, run.ID)

	require.Equal(t, "把周报整理成一页要点", titleForSession(t, run.SessionID), "本地标题按输入起名")
}
