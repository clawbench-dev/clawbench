package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollectionPicked_ExplicitTickWins(t *testing.T) {
	policy := KBCollectionPolicy{Picked: []int64{1, 2}, Unpicked: []int64{2}}
	assert.True(t, CollectionPicked(policy, 1))
	assert.True(t, CollectionPicked(policy, 2), "显式勾上优先于显式取消")
}

func TestCollectionPicked_ExplicitUntick(t *testing.T) {
	policy := KBCollectionPolicy{Unpicked: []int64{7}}
	assert.False(t, CollectionPicked(policy, 7))
}

// 默认表：两边都没写 → 勾上。这一条是产品决定（新建的库自动给所有智能体），
// 也是「空清单 = 全部勾上」这个语义的来源——清理逻辑不能把清单清空，否则
// 权限会反向放开。
func TestCollectionPicked_DefaultIsOn(t *testing.T) {
	assert.True(t, CollectionPicked(KBCollectionPolicy{}, 42), "空清单按默认表读作全勾")
	assert.True(t, CollectionPicked(KBCollectionPolicy{}, 0))
}

func TestKBCollectionPolicyNormalized(t *testing.T) {
	got := KBCollectionPolicy{
		Picked:   []int64{3, 1, 3, 0, -5},
		Unpicked: []int64{9, 2, 9},
	}.Normalized()
	require.Equal(t, []int64{1, 3}, got.Picked, "去重、去非正数、排序")
	require.Equal(t, []int64{2, 9}, got.Unpicked)
}

func TestKBCollectionPolicyNormalized_Empty(t *testing.T) {
	got := KBCollectionPolicy{}.Normalized()
	assert.Empty(t, got.Picked)
	assert.Empty(t, got.Unpicked)
}

// MCPServerExists 的三类来源都要算「存在」：内置服务、用户配的、应用带来的。
func TestMCPServerExists(t *testing.T) {
	t.Run("内置服务永远存在", func(t *testing.T) {
		assert.True(t, MCPServerExists(BuiltinMCPServerName))
	})
	t.Run("用户配的服务存在", func(t *testing.T) {
		PublishMCPSnapshot(MCPConfig{Servers: []MCPServer{{Name: "mine", Transport: MCPTransportStdio, Command: "x"}}})
		t.Cleanup(func() { PublishMCPSnapshot(MCPConfig{}) })
		assert.True(t, MCPServerExists("mine"))
		assert.False(t, MCPServerExists("nope"))
	})
}

// {{AGENT_ID}} 占位符：解析期替换，且不改入参。
func TestWithAgentPlaceholder(t *testing.T) {
	in := []MCPServer{{
		Name: "third",
		Args: []string{"--agent", AgentIDPlaceholder, "--other", "x"},
		Env:  map[string]string{"AGENT": AgentIDPlaceholder, "PLAIN": "keep"},
	}}

	out := withAgentPlaceholder(in, "agent-1")
	require.Len(t, out, 1)
	assert.Equal(t, []string{"--agent", "agent-1", "--other", "x"}, out[0].Args)
	assert.Equal(t, "agent-1", out[0].Env["AGENT"])
	assert.Equal(t, "keep", out[0].Env["PLAIN"])

	// 入参不能被改（ResolveMCPServers 的结果可能被缓存或比较）。
	assert.Equal(t, AgentIDPlaceholder, in[0].Args[1], "不能就地改入参")
	assert.Equal(t, AgentIDPlaceholder, in[0].Env["AGENT"])
}

func TestWithAgentPlaceholder_EmptyAgentIDLeavesServersAlone(t *testing.T) {
	in := []MCPServer{{Name: "s", Args: []string{AgentIDPlaceholder}}}
	out := withAgentPlaceholder(in, "")
	require.Len(t, out, 1)
	assert.Equal(t, AgentIDPlaceholder, out[0].Args[0], "没有身份时不替换（占位符留着）")
}
