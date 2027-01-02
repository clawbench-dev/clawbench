package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeStatusExistsAndCanWriteBack(t *testing.T) {
	require.False(t, NodeStatus("").Exists())
	require.True(t, NodeRunning.Exists())
	require.True(t, NodeRunning.CanWriteBack())
	require.True(t, NodePaused.CanWriteBack())
	require.False(t, NodeSucceeded.CanWriteBack())
}

func TestWorkflowDefinitionTextIncludesDescriptionAndEdges(t *testing.T) {
	wf := &Workflow{
		Name:        "审批流",
		Description: "  两节点示例  ",
		Graph: Graph{
			Nodes: []Node{
				{ID: "a", Name: "第一步", Prompt: "写点东西"},
				{ID: "b", Name: "第二步"},
			},
			Edges: []Edge{{From: "a", To: "b"}},
		},
	}
	text := workflowDefinitionText(wf)
	require.Contains(t, text, "审批流")
	require.Contains(t, text, "两节点示例")
	require.Contains(t, text, "第一步")
	require.Contains(t, text, "写点东西")
	require.Contains(t, text, "连线")
}
