package agentstore

import (
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func preserveAgentAndHarnessGlobals(t *testing.T) {
	t.Helper()
	origAgents := model.GetAgentList()
	origHarnesses := model.GetHarnessList()
	t.Cleanup(func() {
		model.ReplaceAgents(nil, origAgents)
		model.ReplaceHarnesses(nil, origHarnesses)
	})
}

func strPtr(s string) *string { return &s }

func TestHarnessRowHelpers(t *testing.T) {
	setupDB(t)
	preserveAgentAndHarnessGlobals(t)

	require.Error(t, SaveHarnessRow(nil))
	require.Error(t, SaveHarnessRow(&model.Harness{}))

	h := &model.Harness{ID: "h1", Vendor: "v1", Name: "Harness 1"}
	require.NoError(t, SaveHarnessRow(h))
	model.AddHarness(h)

	require.NoError(t, DeleteHarnessRow(""))
	require.NoError(t, DeleteHarnessRow("h1"))

	// 保存失败分支：表不存在。
	_, err := store.UnsafeDBForTest().Exec(`DROP TABLE harnesses`)
	require.NoError(t, err)
	require.Error(t, SaveHarnessRow(&model.Harness{ID: "h2", Vendor: "v", Name: "H2"}))
	require.Error(t, DeleteHarnessRow("h2"))

	// CreateDefaultAgentForHarness：包装调用（表已删，预期报错但不 panic）。
	_, _ = CreateDefaultAgentForHarness(&model.Harness{ID: "h3", Vendor: "v", Name: "H3"})
}

func TestACPHarnessFlagsAndSnapshot(t *testing.T) {
	db := setupDB(t)
	preserveAgentAndHarnessGlobals(t)

	require.NoError(t, SaveHarnessRow(&model.Harness{ID: "h1", Vendor: "v1", Name: "H1"}))
	h1 := model.GetHarness("h1")
	if h1 == nil {
		h1 = &model.Harness{ID: "h1", Vendor: "v1", Name: "H1"}
	}
	model.AddHarness(h1)

	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "A1", Backend: "v1", HarnessID: "h1"}))
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a2", Name: "A2", Backend: "v1", HarnessID: "h1"}))
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "b1", Name: "B1", Backend: "v1"}))
	model.ReplaceAgents(map[string]*model.Agent{
		"a1": {ID: "a1", Name: "A1", Backend: "v1", HarnessID: "h1"},
		"a2": {ID: "a2", Name: "A2", Backend: "v1", HarnessID: "h1"},
		"b1": {ID: "b1", Name: "B1", Backend: "v1"},
	}, []*model.Agent{
		{ID: "a1", Name: "A1", Backend: "v1", HarnessID: "h1"},
		{ID: "a2", Name: "A2", Backend: "v1", HarnessID: "h1"},
		{ID: "b1", Name: "B1", Backend: "v1"},
	})

	// 没有 harness 的 agent：直接 no-op。
	require.NoError(t, MarkAgentACPInitialized("missing"))
	require.NoError(t, ClearAgentACPInitialized("b1"))
	require.NoError(t, ClearHarnessACPInitializedByID(""))
	require.NoError(t, ClearHarnessSnapshotByID(""))

	// 正常标记与清除。
	require.NoError(t, MarkAgentACPInitialized("a1"))
	model.UpdateHarness("h1", func(h *model.Harness) { h.ACPInitialized = true })
	// a1 有同 harness 的兄弟 a2：清除被跳过。
	require.NoError(t, ClearAgentACPInitialized("a1"))

	// 只留 a1（内存与 DB 都删掉 a2）后可以清除。
	_, err := store.WriteExec(`DELETE FROM agents WHERE id = 'a2'`)
	require.NoError(t, err)
	model.ReplaceAgents(map[string]*model.Agent{
		"a1": {ID: "a1", Name: "A1", Backend: "v1", HarnessID: "h1"},
	}, []*model.Agent{
		{ID: "a1", Name: "A1", Backend: "v1", HarnessID: "h1"},
	})
	require.NoError(t, ClearAgentACPInitialized("a1"))

	// DB 侧兄弟检查：内存清空但 DB 里仍有另一个 agent。
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a2", Name: "A2", Backend: "v1", HarnessID: "h1"}))
	model.ReplaceAgents(nil, nil)
	require.NoError(t, ClearAgentACPInitialized("a1"))

	// ClearHarnessSnapshot 按 agent 与按 harness 都覆盖。
	require.NoError(t, ClearHarnessSnapshot("a1"))
	require.NoError(t, ClearHarnessSnapshotByID("h1"))

	// harnesses 表缺失时标记/清除/快照返回错误（agents 表仍在，能解析 harness）。
	_, err = store.UnsafeDBForTest().Exec(`DROP TABLE harnesses`)
	require.NoError(t, err)
	require.Error(t, MarkAgentACPInitialized("a1"))
	require.Error(t, ClearHarnessACPInitializedByID("h1"))
	require.Error(t, ClearHarnessSnapshotByID("h1"))

	// 错误分支：agents 表缺失时 harnessHasOtherAgent 保守返回 true。
	_, err = db.Exec(`DROP TABLE agents`)
	require.NoError(t, err)
	assert.True(t, harnessHasOtherAgent("h1", "a1"))
}

func TestPatchAcpAndPoliciesAndCreateOnHarness(t *testing.T) {
	setupDB(t)
	preserveAgentAndHarnessGlobals(t)

	require.NoError(t, SaveHarnessRow(&model.Harness{ID: "h1", Vendor: "v1", Name: "H1"}))
	h1 := model.GetHarness("h1")
	if h1 == nil {
		h1 = &model.Harness{ID: "h1", Vendor: "v1", Name: "H1"}
	}
	model.AddHarness(h1)

	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "a1", Name: "A1", Backend: "v1", HarnessID: "h1"}))
	require.NoError(t, SaveAgent(store.WriteDB(), &model.Agent{ID: "b1", Name: "B1", Backend: "v1"}))

	// 带 ACP 命令的 patch 写 harness 列并同步内存。
	require.NoError(t, PatchAgentFields("a1", AgentPatch{AcpCommand: strPtr("new-acp")}))
	require.Equal(t, "new-acp", model.GetHarness("h1").AcpCommand)
	// 无 harness 的 agent：no-op。
	require.NoError(t, PatchAgentFields("b1", AgentPatch{AcpCommand: strPtr("ignored")}))

	// KB 清单 patch。
	require.NoError(t, PatchAgentFields("a1", AgentPatch{
		KBCollections: &model.KBCollectionPolicy{Picked: []int64{1, 2}, Unpicked: []int64{3}},
	}))

	// harnesses 表缺失 → applyAcpCommandPatch 返回错误。
	_, err := store.UnsafeDBForTest().Exec(`DROP TABLE harnesses`)
	require.NoError(t, err)
	require.Error(t, PatchAgentFields("a1", AgentPatch{AcpCommand: strPtr("x")}))

	// CreateAgentOnHarness：空 harness 报错；正常 harness 创建成功。
	_, err = CreateAgentOnHarness("n1", "s1", "")
	require.ErrorIs(t, err, ErrAcpCommandRequired)
	created, err := CreateAgentOnHarness("n2", "s2", "h1")
	require.NoError(t, err)
	assert.NotEmpty(t, created.ID)

	// CreateCustomACPAgent：保存 harness 失败时返回包装错误。
	_, err = CreateCustomACPAgent("custom", "cmd")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "save custom acp harness")
}

func TestDuplicateAgentVendorFallbackAndPrunePublishes(t *testing.T) {
	setupDB(t)
	preserveAgentAndHarnessGlobals(t)

	// DuplicateAgent 在 Backend 为空时从 harness 取 vendor。
	h := &model.Harness{ID: "h1", Vendor: "vendor-x", Name: "H1"}
	require.NoError(t, SaveHarnessRow(h))
	model.AddHarness(h)
	src := &model.Agent{ID: "src", Name: "Source", HarnessID: "h1"}
	model.ReplaceAgents(map[string]*model.Agent{"src": src}, []*model.Agent{src})
	dup, err := DuplicateAgent("src", "Copy")
	require.NoError(t, err)
	assert.Contains(t, dup.ID, "vendor-x-")
	require.NoError(t, SaveAgent(store.WriteDB(), src))

	// 清理函数在有内存副本时同步内存清单。
	pruneAgent := &model.Agent{
		ID: "p1", Name: "P1", Backend: "v1",
		KBCollections: model.KBCollectionPolicy{Picked: []int64{1, 2}, Unpicked: []int64{3}},
		MCPServers:    model.MCPServerPolicy{Picked: []string{"keep", "gone"}},
		SkillAllow:    []string{"sk-keep", "sk-gone"},
		SkillUnpicked: []string{"sk-unpicked-gone"},
	}
	require.NoError(t, SaveAgent(store.WriteDB(), pruneAgent))
	model.ReplaceAgents(map[string]*model.Agent{"p1": pruneAgent}, []*model.Agent{pruneAgent})

	changed, err := PruneKBCollections(func(id int64) bool { return id == 1 })
	require.NoError(t, err)
	assert.Equal(t, 1, changed)
	assert.Equal(t, []int64{1}, model.GetAgent("p1").KBCollections.Picked)

	changed, err = PruneMCPServers(func(n string) bool { return n == "keep" })
	require.NoError(t, err)
	assert.Equal(t, 1, changed)
	assert.Equal(t, []string{"keep"}, model.GetAgent("p1").MCPServers.Picked)

	changed, err = PruneSkillNames(func(n string) bool { return n == "sk-keep" })
	require.NoError(t, err)
	assert.Equal(t, 1, changed)
	assert.Equal(t, []string{"sk-keep"}, model.GetAgent("p1").SkillAllow)
	assert.Empty(t, model.GetAgent("p1").SkillUnpicked)
}
