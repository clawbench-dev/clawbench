package workflow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkGraphVariables 的表驱动测试：三类「运行时取不到值」的提示词引用。
// 这些都能在保存之后、运行之前报出来（checkWorkflow），别再等节点跑到一半
// 才落「已暂停 · 提示词引用了不存在的节点」。
func TestCheckGraphVariables(t *testing.T) {
	withPrompt := func(g Graph, id, prompt string) Graph {
		for i := range g.Nodes {
			if g.Nodes[i].ID == id {
				g.Nodes[i].Prompt = prompt
			}
		}
		return g
	}
	tests := []struct {
		name  string
		g     Graph
		check func(t *testing.T, issues []Issue)
	}{
		{
			name: "{{step:id}} 指向不存在的节点",
			g:    withPrompt(lineGraph("a", "b"), "b", "参考 {{step:ghost}}"),
			check: func(t *testing.T, issues []Issue) {
				require.Len(t, issues, 1)
				assert.Contains(t, issues[0].Message, "不存在的节点：ghost")
				assert.Equal(t, "b", issues[0].NodeID)
				assert.Equal(t, IssueKindConfig, issues[0].Kind)
			},
		},
		{
			name: "{{prev}} 写在入口节点",
			g:    withPrompt(lineGraph("a", "b"), "a", "上一步：{{prev}}"),
			check: func(t *testing.T, issues []Issue) {
				require.Len(t, issues, 1)
				assert.Contains(t, issues[0].Message, "入口节点")
				assert.Equal(t, "a", issues[0].NodeID)
			},
		},
		{
			name: "{{step:id}} 引用非上游节点",
			g: func() Graph {
				// a → b → c，b 引用后面的 c（下游），永远取不到。
				return withPrompt(lineGraph("a", "b", "c"), "b", "参考 {{step:c}}")
			}(),
			check: func(t *testing.T, issues []Issue) {
				require.Len(t, issues, 1)
				assert.Contains(t, issues[0].Message, "不在它前面的节点：c")
			},
		},
		{
			name: "引用上游节点合法",
			g:    withPrompt(lineGraph("a", "b", "c"), "c", "参考 {{step:a}} 与 {{prev}}"),
			check: func(t *testing.T, issues []Issue) {
				assert.Empty(t, issues)
			},
		},
		{
			name: "回边场景：节点引用自己上一轮的产出合法",
			g: func() Graph {
				g := lineGraph("a", "b")
				g.Edges = append(g.Edges, edge("e_back", "b", "a"))
				return withPrompt(g, "a", "上一轮：{{step:a}}")
			}(),
			check: func(t *testing.T, issues []Issue) {
				assert.Empty(t, issues)
			},
		},
		{
			name: "{{ prev }} 带空格也算",
			g:    withPrompt(lineGraph("a", "b"), "a", "上一步：{{ prev }}"),
			check: func(t *testing.T, issues []Issue) {
				require.Len(t, issues, 1)
				assert.Contains(t, issues[0].Message, "入口节点")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, checkGraphVariables(tt.g.normalized()))
		})
	}
}

// checkWorkflow 是运行前唯一判定：结构 + 配置 + 变量引用都算，且每条带 kind。
func TestCheckWorkflow_CombinesAllKinds(t *testing.T) {
	g := Graph{Version: 1, Nodes: []Node{
		// 入口：提示词为空（config）+ 用了 {{prev}}（config）。
		{ID: "a", Type: NodeTypeAgent, Name: "入口", AgentID: "claude", Prompt: "{{prev}}"},
		// 悬空边的图同时结构不合法。
	}}
	g.Edges = []Edge{edge("e1", "a", "missing")}
	g = g.normalized()

	issues := checkWorkflow(g)
	require.NotEmpty(t, issues)
	kinds := map[string]bool{}
	for _, is := range issues {
		kinds[is.Kind] = true
	}
	assert.True(t, kinds[IssueKindStructure], "悬空边应报结构问题")
	assert.True(t, kinds[IssueKindConfig], "空提示词 / 变量引用应报配置问题")

	// 完整的图没有任何问题。
	assert.Empty(t, checkWorkflow(lineGraph("a", "b").normalized()))
}
