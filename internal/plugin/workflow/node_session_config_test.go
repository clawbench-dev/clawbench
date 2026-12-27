package workflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// 节点会话要自己说清自己是什么配置：画布上这一步配的模型 / 思考深度 / 模式，
// 在会话创建时一起写进那条会话。
//
// 为什么要钉：节点视图的信息条与设置抽屉读的就是这条会话的状态
// （GET /api/ai/session/settings）。以前只写了模型，思考深度与模式只在跑的那一轮
// 作为临时参数传下去（nodeTurnConfig），会话自己没存 —— 于是信息条显示的永远是
// 专家默认值，用户在画布上给某一步选的「High / 只读」看不见。
//
// 跑的时候仍然优先读会话里的值（nodeTurnConfig），所以写进来只是让读取侧看得见。
func TestRunner_NodeSessionRecordsCanvasConfig(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	withTestAgents(t, &model.Agent{ID: "ag-cfg", Name: "配置专家", Backend: "bogus-backend"})

	run := &Run{ID: "r_cfg", WorkflowID: "wf", WorkflowName: "流", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_run"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_run")

	e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID,
		Node: Node{
			ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-cfg", Prompt: "做", TimeoutSec: 10,
			Model: "canvas-model", ThinkingEffort: "high", ModeID: "read",
		},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流", Interactive: true,
	})

	// 节点会话 id 写在执行行上；它自己的 context_state 里就是画布上配的那份。
	got, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.NotEmpty(t, got.SessionID, "节点会话应当已创建")

	assert.Equal(t, "canvas-model", service.GetSessionModel(got.SessionID), "模型写进 model 列")
	assert.Equal(t, "read", service.GetSessionModeID(got.SessionID), "模式记进会话自己的 context_state")

	effort, effortModel, ok := service.UserThinkingEffortPick(got.SessionID)
	require.True(t, ok, "思考深度要作为会话自己的选择记下来")
	assert.Equal(t, "high", effort)
	assert.Equal(t, "canvas-model", effortModel, "档位要记下它是在哪个模型下选的")
}

// 画布上没配的字段不要凭空写：留空表示「跟专家默认」，由读取侧回落。
func TestRunner_NodeSessionLeavesUnsetCanvasConfigEmpty(t *testing.T) {
	useWorkflowRunDB(t)
	quietStreamsAll(t)
	project := newProjectDir(t)
	withTestAgents(t, &model.Agent{ID: "ag-empty", Name: "空配置专家", Backend: "bogus-backend"})

	run := &Run{ID: "r_cfg2", WorkflowID: "wf", WorkflowName: "流", Snapshot: lineGraph("a").normalized(), Status: RunRunning, SessionID: "sess_run"}
	require.NoError(t, insertRun(run))
	row := &RunNode{RunID: run.ID, NodeID: "a", NodeName: "a", NodeType: "agent", ExecSeq: 0, Status: NodeRunning}
	require.NoError(t, insertRunNode(row))
	e := newEngine(run, project, "sess_run")

	e.runAgentNode(context.Background(), nodeStart{
		RunID: run.ID, RunNodeID: row.ID,
		Node:        Node{ID: "a", Name: "a", Type: NodeTypeAgent, AgentID: "ag-empty", Prompt: "做", TimeoutSec: 10},
		ProjectPath: project, RunSessionID: "sess_run", WorkflowName: "流", Interactive: true,
	})

	got, err := latestRunNode(run.ID, "a", 0)
	require.NoError(t, err)
	require.NotEmpty(t, got.SessionID)
	assert.Equal(t, "", service.GetSessionModel(got.SessionID))
	assert.Equal(t, "", service.GetSessionModeID(got.SessionID))
	_, _, ok := service.UserThinkingEffortPick(got.SessionID)
	assert.False(t, ok, "没配就不该留下一条「用户选过」的记录")
}
