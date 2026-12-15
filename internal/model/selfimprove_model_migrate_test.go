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
