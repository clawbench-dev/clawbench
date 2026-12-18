package agentstore_test

import (
	"testing"

	"clawbench/internal/agentstore"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 名单清理：删掉一个 MCP 服务 / 技能 / 知识库之后，把它从所有智能体的清单里
// 摘掉。不做的话会「同名复活」——删掉服务 A、名单里留着 "A"，以后新建一个
// 也叫 "A" 的服务，所有当初取消过 A 的智能体直接变成「取消新 A」。

// seedAgent 建一条带指定清单的智能体，返回它的 id。
func seedAgent(t *testing.T, id string, mutate func(a *model.Agent)) string {
	t.Helper()
	db := setupTestDBForAgents(t)
	_ = db
	agent := &model.Agent{
		ID:      id,
		Name:    id,
		Backend: "codebuddy",
	}
	if mutate != nil {
		mutate(agent)
	}
	require.NoError(t, agentstore.SaveAgent(store.WriteDB(), agent))
	return id
}

// 知识库清理：不存在的编号从两份名单里都摘掉，存在的留着。
func TestPruneKBCollections_DropsMissingIDs(t *testing.T) {
	seedAgent(t, "a1", func(a *model.Agent) {
		a.KBCollections = model.KBCollectionPolicy{
			Picked:   []int64{1, 2},
			Unpicked: []int64{3, 4},
		}
	})

	// 只有 1 和 3 还在（2、4 被删了）。
	exists := func(id int64) bool { return id == 1 || id == 3 }
	changed, err := agentstore.PruneKBCollections(exists)
	require.NoError(t, err)
	assert.Equal(t, 1, changed)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, []int64{1}, agents[0].KBCollections.Picked)
	assert.Equal(t, []int64{3}, agents[0].KBCollections.Unpicked)
}

// 全部都在 → 不写库、返回 0。
func TestPruneKBCollections_NoChange(t *testing.T) {
	seedAgent(t, "a2", func(a *model.Agent) {
		a.KBCollections = model.KBCollectionPolicy{Picked: []int64{1}}
	})
	changed, err := agentstore.PruneKBCollections(func(int64) bool { return true })
	require.NoError(t, err)
	assert.Equal(t, 0, changed)
}

// **判据返回 true 表示「查不到就当作还在」**：知识库功能关掉时
// CollectionExists 对所有 id 返回 true，清理必须一条都不删——否则清单被清空
// 而空清单按默认表读作「全部勾上」，等于把取消过的库重新放开给那个智能体。
func TestPruneKBCollections_KeepsEverythingWhenExistenceIsUnknown(t *testing.T) {
	seedAgent(t, "a3", func(a *model.Agent) {
		a.KBCollections = model.KBCollectionPolicy{
			Picked:   []int64{1, 2},
			Unpicked: []int64{3},
		}
	})
	changed, err := agentstore.PruneKBCollections(func(int64) bool { return true })
	require.NoError(t, err)
	assert.Equal(t, 0, changed, "判据说「都在」时不能删任何东西")

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, []int64{3}, agents[0].KBCollections.Unpicked, "取消名单必须原样保留")
}

// MCP 清理：同名服务删掉后名字从两份名单里摘掉。
func TestPruneMCPServers_DropsMissingNames(t *testing.T) {
	seedAgent(t, "a4", func(a *model.Agent) {
		a.MCPServers = model.MCPServerPolicy{
			Picked:   []string{"keep", "gone"},
			Unpicked: []string{"also-gone", "keep2"},
		}
	})

	changed, err := agentstore.PruneMCPServers(func(n string) bool {
		return n == "keep" || n == "keep2"
	})
	require.NoError(t, err)
	assert.Equal(t, 1, changed)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, []string{"keep"}, agents[0].MCPServers.Picked)
	assert.Equal(t, []string{"keep2"}, agents[0].MCPServers.Unpicked)
}

// 技能清理：已不存在的技能名从 skill_allow / skill_unpicked 里摘掉。
func TestPruneSkillNames_DropsMissingNames(t *testing.T) {
	seedAgent(t, "a5", func(a *model.Agent) {
		a.SkillAllow = []string{"keep", "gone"}
		a.SkillUnpicked = []string{"also-gone"}
	})

	changed, err := agentstore.PruneSkillNames(func(n string) bool { return n == "keep" })
	require.NoError(t, err)
	assert.Equal(t, 1, changed)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, []string{"keep"}, agents[0].SkillAllow)
	assert.Empty(t, agents[0].SkillUnpicked)
}

// 清理只动它自己那一列：并发的 PATCH 改了别的清单时，不能被旧快照盖掉。
//
// 这里直接验证「只写这一列」的实现方式：把 MCP 清单设成 A，然后跑知识库清理，
// MCP 清单必须还是 A（哪怕清理读到的快照里它也是 A——关键是清理不写那一列）。
func TestPruneKBCollections_LeavesOtherListsAlone(t *testing.T) {
	seedAgent(t, "a6", func(a *model.Agent) {
		a.KBCollections = model.KBCollectionPolicy{Picked: []int64{1, 2}}
		a.MCPServers = model.MCPServerPolicy{Picked: []string{"mine"}}
		a.SkillAllow = []string{"sk"}
	})

	// 只清知识库：2 没了。
	_, err := agentstore.PruneKBCollections(func(id int64) bool { return id == 1 })
	require.NoError(t, err)

	agents, err := agentstore.LoadAgentsFromDB()
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, []int64{1}, agents[0].KBCollections.Picked)
	assert.Equal(t, []string{"mine"}, agents[0].MCPServers.Picked, "MCP 清单不能被知识库清理动")
	assert.Equal(t, []string{"sk"}, agents[0].SkillAllow, "技能清单不能被知识库清理动")
}
