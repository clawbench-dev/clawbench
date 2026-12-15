package model

import "testing"

// TestMigrateLegacyHelperModel covers the one-way rename ai_summary →
// helper_model. The point is that an install upgrading with a configured
// 「摘要模型」 keeps it: drop it and all 10 scenes report "no model configured"
// on first boot.
func TestMigrateLegacyHelperModel(t *testing.T) {
	raw := map[string]any{
		"ai_summary": map[string]any{
			"provider_id": float64(7),
			"model":       "gpt-4o-mini",
		},
	}
	cfg := Config{}
	presence := map[string]bool{}
	MigrateLegacyHelperModel(raw, &cfg, presence)

	if cfg.HelperModel.ProviderID == nil || *cfg.HelperModel.ProviderID != 7 {
		t.Fatalf("ProviderID = %v, want 7", cfg.HelperModel.ProviderID)
	}
	if cfg.HelperModel.Model != "gpt-4o-mini" {
		t.Errorf("Model = %q, want gpt-4o-mini", cfg.HelperModel.Model)
	}
	// presence follows, or ApplyDefaults would treat a real migration as "the
	// user never wrote this key".
	if !presence["helper_model.provider_id"] || !presence["helper_model.model"] {
		t.Errorf("presence = %v, want the helper_model paths marked", presence)
	}
}

// A pre-provider-binding config carries the legacy endpoint block instead of a
// provider row. That shape must migrate too — those installs never wrote a
// provider_id.
func TestMigrateLegacyHelperModel_LegacyEndpointBlock(t *testing.T) {
	raw := map[string]any{
		"ai_summary": map[string]any{
			"model":  "legacy-model",
			"format": "openai",
			"api": map[string]any{
				"base_url": "https://legacy.example/v1",
				"key":      "sk-legacy",
			},
		},
	}
	cfg := Config{}
	MigrateLegacyHelperModel(raw, &cfg, map[string]bool{})

	if cfg.HelperModel.API.BaseURL != "https://legacy.example/v1" {
		t.Errorf("API.BaseURL = %q", cfg.HelperModel.API.BaseURL)
	}
	if cfg.HelperModel.API.Key != "sk-legacy" {
		t.Errorf("API.Key = %q", cfg.HelperModel.API.Key)
	}
	if cfg.HelperModel.Format != "openai" {
		t.Errorf("Format = %q, want openai", cfg.HelperModel.Format)
	}
	if cfg.HelperModel.Model != "legacy-model" {
		t.Errorf("Model = %q", cfg.HelperModel.Model)
	}
}

// Both blocks present means the user already configured the new name; the old
// block is residue and must not overwrite a value that is live.
func TestMigrateLegacyHelperModel_NewValueWins(t *testing.T) {
	pid := int64(3)
	cfg := Config{HelperModel: HelperModelConfig{ProviderID: &pid, Model: "new-model"}}
	raw := map[string]any{
		"ai_summary": map[string]any{"provider_id": float64(9), "model": "old-model"},
	}
	MigrateLegacyHelperModel(raw, &cfg, map[string]bool{})

	if cfg.HelperModel.ProviderID == nil || *cfg.HelperModel.ProviderID != 3 {
		t.Fatalf("ProviderID = %v, want 3 (the new block)", cfg.HelperModel.ProviderID)
	}
	if cfg.HelperModel.Model != "new-model" {
		t.Errorf("Model = %q, want new-model", cfg.HelperModel.Model)
	}
}

// Nothing to migrate: an empty/absent block is a no-op rather than writing
// zero values over a good config.
func TestMigrateLegacyHelperModel_NoLegacyBlock(t *testing.T) {
	pid := int64(5)
	cfg := Config{HelperModel: HelperModelConfig{ProviderID: &pid, Model: "keep-me"}}
	MigrateLegacyHelperModel(map[string]any{}, &cfg, map[string]bool{})

	if cfg.HelperModel.ProviderID == nil || *cfg.HelperModel.ProviderID != 5 {
		t.Fatalf("ProviderID = %v, want 5", cfg.HelperModel.ProviderID)
	}
	if cfg.HelperModel.Model != "keep-me" {
		t.Errorf("Model = %q, want keep-me", cfg.HelperModel.Model)
	}
}

// The write path must drop the old key, or it survives forever and a hand-edit
// of it looks effective while nothing reads it.
func TestDropLegacyHelperModelKey(t *testing.T) {
	raw := map[string]any{
		"ai_summary":   map[string]any{"model": "old"},
		"helper_model": map[string]any{"model": "new"},
	}
	DropLegacyHelperModelKey(raw)

	if _, still := raw["ai_summary"]; still {
		t.Error("ai_summary survived the cleanup")
	}
	if _, kept := raw["helper_model"]; !kept {
		t.Error("helper_model was deleted along with the legacy key")
	}
}
