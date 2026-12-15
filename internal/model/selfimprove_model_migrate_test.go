package model

import "testing"

// 「自我提升模型」从 self_improve 的两个字段搬进辅助模型的一个场景。
//
// 这是升级不丢配置的唯一保证：旧字段的类型化成员已经不存在，不搬就等于
// 「明明配过整理模型，升级后变成跟随通用辅助模型」。
func TestMigrateLegacySelfImproveModel(t *testing.T) {
	raw := map[string]any{
		"self_improve": map[string]any{
			"provider_id": float64(9),
			"model":       "cheap-model",
		},
	}
	var cfg Config
	presence := map[string]bool{}

	MigrateLegacySelfImproveModel(raw, &cfg, presence)

	entry, ok := cfg.HelperModel.Tasks[SummaryTaskSelfImprove]
	if !ok {
		t.Fatal("the legacy pair must land on helper_model.tasks.self_improve")
	}
	if entry.ProviderID == nil || *entry.ProviderID != 9 {
		t.Fatalf("provider = %v, want 9", entry.ProviderID)
	}
	if entry.Model != "cheap-model" {
		t.Errorf("model = %q, want cheap-model", entry.Model)
	}
	if !presence["helper_model.tasks.self_improve.provider_id"] {
		t.Error("presence must be marked, or ApplyDefaults treats the move as 'never written'")
	}
}

// 空的一对（没配过）不产生任务条目 —— 那正是「跟随通用辅助模型」的意思。
func TestMigrateLegacySelfImproveModel_EmptyPairIsNoEntry(t *testing.T) {
	raw := map[string]any{"self_improve": map[string]any{"provider_id": nil, "model": ""}}
	var cfg Config

	MigrateLegacySelfImproveModel(raw, &cfg, map[string]bool{})

	if cfg.HelperModel.Tasks != nil {
		t.Errorf("tasks = %v, want nil (nothing was configured)", cfg.HelperModel.Tasks)
	}
}

// 新写法已经存在时旧键不能覆盖它：两块同时出现说明用户已经在新名字下配过，
// 旧键只是手改留下的残渣。
func TestMigrateLegacySelfImproveModel_NewValueWins(t *testing.T) {
	pid := int64(3)
	raw := map[string]any{"self_improve": map[string]any{"provider_id": float64(9), "model": "old"}}
	cfg := Config{HelperModel: HelperModelConfig{
		Tasks: map[SummaryTask]SummaryTaskConfig{
			SummaryTaskSelfImprove: {ProviderID: &pid, Model: "new"},
		},
	}}

	MigrateLegacySelfImproveModel(raw, &cfg, map[string]bool{})

	got := cfg.HelperModel.Tasks[SummaryTaskSelfImprove]
	if got.Model != "new" || got.ProviderID == nil || *got.ProviderID != 3 {
		t.Errorf("the new spelling must win, got %+v", got)
	}
}

// 写配置时旧键要删掉，否则手改它看起来有效、其实没人在读。
func TestDropLegacySelfImproveModelKeys(t *testing.T) {
	raw := map[string]any{
		"self_improve": map[string]any{
			"provider_id": float64(9),
			"model":       "m",
			"enabled":     true,
		},
	}

	DropLegacySelfImproveModelKeys(raw)

	section := raw["self_improve"].(map[string]any)
	if _, ok := section["provider_id"]; ok {
		t.Error("provider_id must be removed")
	}
	if _, ok := section["model"]; ok {
		t.Error("model must be removed")
	}
	if _, ok := section["enabled"]; !ok {
		t.Error("the rest of the block must stay untouched")
	}
}

// 旧 self_improve.model 只有 model、没有 provider_id：这是半套条目，场景永远
// 回落不到（解析要求有提供商）。不生成条目，也不留个看起来有效其实无效的键。
func TestMigrateLegacySelfImproveModel_ModelWithoutProviderIsDropped(t *testing.T) {
	raw := map[string]any{"self_improve": map[string]any{"provider_id": nil, "model": "orphan-model"}}
	var cfg Config

	MigrateLegacySelfImproveModel(raw, &cfg, map[string]bool{})

	if cfg.HelperModel.Tasks != nil {
		t.Errorf("tasks = %v, want nil (a model without a provider is not a binding)", cfg.HelperModel.Tasks)
	}
}

// 中间开发版本的旧场景名（不在 SummaryTaskOrder 里）加载时清掉。
func TestDropUnknownHelperModelTasks(t *testing.T) {
	pid := int64(7)
	cfg := Config{HelperModel: HelperModelConfig{
		Tasks: map[SummaryTask]SummaryTaskConfig{
			"text_translate": {ProviderID: &pid, Model: "m"},
			"session_title":  {ProviderID: &pid, Model: "m"},
			SummaryTaskNextStep: {ProviderID: &pid, Model: "keep"},
		},
	}}

	DropUnknownHelperModelTasks(&cfg)

	if len(cfg.HelperModel.Tasks) != 1 {
		t.Fatalf("tasks = %v, want only next_step", cfg.HelperModel.Tasks)
	}
	if _, ok := cfg.HelperModel.Tasks[SummaryTaskNextStep]; !ok {
		t.Error("a known scene must be kept")
	}

	// 全部是未知场景时回到 nil，GET 不会回显空 map。
	cfg.HelperModel.Tasks = map[SummaryTask]SummaryTaskConfig{"mail_translate": {ProviderID: &pid}}
	DropUnknownHelperModelTasks(&cfg)
	if cfg.HelperModel.Tasks != nil {
		t.Errorf("tasks = %v, want nil when nothing known remains", cfg.HelperModel.Tasks)
	}
}

// tasks_cleared 是 PATCH 的控制字段，不能留在磁盘 raw 里；清 provider_id 时
// legacy api/format 也要一并删掉。
func TestDropTransientAndLegacyEndpoint(t *testing.T) {
	raw := map[string]any{
		"helper_model": map[string]any{
			"tasks_cleared": true,
			"provider_id":   nil,
			"format":        "openai",
			"api":           map[string]any{"base_url": "https://legacy.example/v1"},
		},
	}

	DropTransientHelperModelKeys(raw)
	DropLegacyHelperModelEndpoint(raw)

	hm := raw["helper_model"].(map[string]any)
	if _, ok := hm["tasks_cleared"]; ok {
		t.Error("tasks_cleared must be removed")
	}
	if _, ok := hm["api"]; ok {
		t.Error("legacy api must be removed once provider_id is absent")
	}
	if _, ok := hm["format"]; ok {
		t.Error("legacy format must be removed once provider_id is absent")
	}
}
