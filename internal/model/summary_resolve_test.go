package model

import "testing"

// 场景 → 模型 的优先级：场景自己配的 > （自我提升的旧字段）> 通用辅助模型。
// 这三条顺序错了，用户单独配的模型会被忽略，那正是这次要解决的问题。
func TestResolveHelperModelConfig_TaskWins(t *testing.T) {
	prevHelper, prevTasks := ConfigInstance.HelperModel, ConfigInstance.HelperModel.Tasks
	t.Cleanup(func() {
		ConfigInstance.HelperModel = prevHelper
		ConfigInstance.HelperModel.Tasks = prevTasks
	})

	general, task := int64(1), int64(2)
	ConfigInstance.HelperModel = HelperModelConfig{
		ProviderID: &general,
		Model:      "general-model",
		Tasks: map[SummaryTask]SummaryTaskConfig{
			SummaryTaskSessionTitle: {ProviderID: &task, Model: "title-model"},
		},
	}

	if got := ResolveHelperModelConfig(SummaryTaskSessionTitle).Model; got != "title-model" {
		t.Errorf("session title model = %q, want title-model (the scene's own)", got)
	}
	if got := ResolveHelperModelConfig(SummaryTaskNextStep).Model; got != "general-model" {
		t.Errorf("next-step model = %q, want general-model (no scene binding)", got)
	}
}

// 没给场景单独配的，必须回落到通用辅助模型 —— 这是升级后行为不变的前提。
func TestResolveHelperModelConfig_FallsBackToGeneral(t *testing.T) {
	prev := ConfigInstance.HelperModel
	t.Cleanup(func() { ConfigInstance.HelperModel = prev })

	general := int64(4)
	ConfigInstance.HelperModel = HelperModelConfig{ProviderID: &general, Model: "general"}

	for _, meta := range SummaryTaskOrder() {
		got := ResolveHelperModelConfig(meta.ID)
		if got.ProviderID == nil || *got.ProviderID != general {
			t.Fatalf("task %s = %v, want the general provider %d", meta.ID, got.ProviderID, general)
		}
		if got.Model != "general" {
			t.Errorf("task %s model = %q, want general", meta.ID, got.Model)
		}
	}
}

// 「一键全部用同一个」= 清空每个场景自己的配置，全部回到通用辅助模型。
func TestClearHelperModelTasks(t *testing.T) {
	prev := ConfigInstance.HelperModel
	t.Cleanup(func() { ConfigInstance.HelperModel = prev })

	a, b := int64(1), int64(2)
	ConfigInstance.HelperModel = HelperModelConfig{
		Tasks: map[SummaryTask]SummaryTaskConfig{
			SummaryTaskSessionTitle: {ProviderID: &a, Model: "m1"},
			SummaryTaskNextStep:     {ProviderID: &b, Model: "m2"},
		},
	}
	if n := HelperModelTaskCount(); n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}

	ClearHelperModelTasks()

	if n := HelperModelTaskCount(); n != 0 {
		t.Errorf("count after clear = %d, want 0", n)
	}
	if ConfigInstance.HelperModel.Tasks != nil {
		t.Errorf("tasks = %v, want nil", ConfigInstance.HelperModel.Tasks)
	}
}

// SetHelperModelTask(nil) 清掉一个场景 → 该场景回到跟随通用辅助模型。
func TestSetHelperModelTask_Clear(t *testing.T) {
	prev := ConfigInstance.HelperModel
	t.Cleanup(func() { ConfigInstance.HelperModel = prev })

	pid := int64(5)
	SetHelperModelTask(SummaryTaskSessionTitle, &pid, "m")
	if !TaskBinding(SummaryTaskSessionTitle).HasOwnBinding() {
		t.Fatal("task should have its own binding after Set")
	}

	SetHelperModelTask(SummaryTaskSessionTitle, nil, "")
	if TaskBinding(SummaryTaskSessionTitle).HasOwnBinding() {
		t.Error("task still has its own binding after being cleared")
	}
	if n := HelperModelTaskCount(); n != 0 {
		t.Errorf("count = %d, want 0", n)
	}
}

// 场景表里的每个键都必须能被查回自己的元数据 —— 校验逻辑依赖它（配置里写了个
// 不认识的场景名要被拒，而不是存下来没人读）。
//
// 显示用的中文名/说明在前端（web/src/i18n/locales 的 helperScene* 键），后端
// 这张表只有 id。
func TestSummaryTaskOrder_UniqueAndResolvable(t *testing.T) {
	seen := map[SummaryTask]bool{}
	for _, m := range SummaryTaskOrder() {
		if seen[m.ID] {
			t.Errorf("duplicate task id %q", m.ID)
		}
		seen[m.ID] = true
		if got, ok := SummaryTaskByID(m.ID); !ok || got.ID != m.ID {
			t.Errorf("SummaryTaskByID(%q) = %v, %v", m.ID, got, ok)
		}
	}
	if len(seen) != 10 {
		t.Errorf("%d tasks, want 10", len(seen))
	}
	if _, ok := SummaryTaskByID("nope"); ok {
		t.Error("an unknown task id must not resolve")
	}
}
