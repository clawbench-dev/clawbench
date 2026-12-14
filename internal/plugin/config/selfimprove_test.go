package config

import (
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelfImprove_DefaultsAndPresence(t *testing.T) {
	// Missing keys get the documented defaults; enabled stays OFF (zero = off).
	cfg := &model.Config{}
	SelfImprove.Defaults(cfg, func(string) bool { return false })
	s := cfg.SelfImprove
	assert.False(t, s.Enabled)
	assert.Equal(t, "24h", s.Interval)
	assert.Equal(t, "03:00", s.At)
	assert.Equal(t, "30m", s.MaxDuration)
	assert.True(t, s.CatchUp)
	assert.True(t, s.ProjectContext, "project_context defaults ON")
	assert.Equal(t, 5, s.MaxSkillWrites)
	assert.Equal(t, 20, s.MaxSessionsPerRun)
	assert.True(t, s.MemoryInjectEnabled)
	assert.Equal(t, 1500, s.MemoryInjectLimit)
	assert.Equal(t, 100, s.MemoryMaxEntries)
	assert.Equal(t, 7, s.MemoryCheckupDays)
	assert.Equal(t, 2, s.PromoteMinProjects)
	assert.Equal(t, 20, s.HistoryKeepVersions)
	assert.Equal(t, 30, s.HistoryKeepDays)
	assert.Equal(t, 200, s.RejectedKeep)

	// An explicit false for a sub-switch survives: presence is what matters.
	cfg = &model.Config{}
	present := func(k string) bool {
		return k == "self_improve.catch_up" || k == "self_improve.memory_inject_enabled" ||
			k == "self_improve.log_reads" || k == "self_improve.project_context"
	}
	SelfImprove.Defaults(cfg, present)
	assert.False(t, cfg.SelfImprove.CatchUp)
	assert.False(t, cfg.SelfImprove.MemoryInjectEnabled)
	assert.False(t, cfg.SelfImprove.LogReads)
	assert.False(t, cfg.SelfImprove.ProjectContext, "an explicit false survives the upgrade")
}

func TestSelfImprove_ApplyRoundTrip(t *testing.T) {
	cfg := &model.Config{SelfImprove: model.SelfImproveConfig{Enabled: true, Interval: "24h", At: "03:00", MaxDuration: "30m", CatchUp: true, MaxInputTokens: 100, MaxSkillWrites: 5, PromoteMinProjects: 2, HistoryKeepVersions: 20, HistoryKeepDays: 30, RejectedKeep: 200, MemoryInjectEnabled: true, MemoryInjectLimit: 1500, MemoryMaxEntries: 100, MemoryCheckupDays: 7}}
	patch := map[string]any{
		"self_improve": map[string]any{
			"enabled":               false,
			"interval":              "12h",
			"at":                    "04:30",
			"max_duration":          "1h",
			"catch_up":              false,
			"provider_id":           float64(9),
			"model":                 "m",
			"max_input_tokens":      float64(1000),
			"max_skill_writes":      float64(3),
			"allow_create_skill":    true,
			"allow_cross_project":   true,
			"allow_promote_global":  true,
			"promote_min_projects":  float64(3),
			"inject_managed_only":   false,
			"inject_pinned":         false,
			"log_reads":             false,
			"apply_on_timer":        false,
			"history_keep_versions": float64(9),
			"history_keep_days":     float64(8),
			"rejected_keep":         float64(7),
			"max_sessions_per_run":  float64(30),
			"project_context":       false,
			"memory_inject_enabled": false,
			"memory_inject_limit":   float64(900),
			"memory_max_entries":    float64(40),
			"memory_checkup_days":   float64(3),
		},
	}
	require.NoError(t, SelfImprove.Validate(patch))
	SelfImprove.Apply(cfg, patch)
	s := cfg.SelfImprove
	assert.False(t, s.Enabled)
	assert.Equal(t, "12h", s.Interval)
	assert.Equal(t, "04:30", s.At)
	assert.Equal(t, "1h", s.MaxDuration)
	assert.False(t, s.CatchUp)
	require.NotNil(t, s.ProviderID)
	assert.Equal(t, int64(9), *s.ProviderID)
	assert.Equal(t, "m", s.Model)
	assert.Equal(t, 1000, s.MaxInputTokens)
	assert.Equal(t, 3, s.MaxSkillWrites)
	assert.True(t, s.AllowCreateSkill)
	assert.True(t, s.AllowCrossProject)
	assert.True(t, s.AllowPromoteGlobal)
	assert.Equal(t, 3, s.PromoteMinProjects)
	assert.False(t, s.InjectManagedOnly)
	assert.False(t, s.InjectPinned)
	assert.False(t, s.LogReads)
	assert.False(t, s.ApplyOnTimer)
	assert.Equal(t, 9, s.HistoryKeepVersions)
	assert.Equal(t, 8, s.HistoryKeepDays)
	assert.Equal(t, 7, s.RejectedKeep)
	assert.Equal(t, 30, s.MaxSessionsPerRun)
	assert.False(t, s.ProjectContext, "the round trip carries the switch in both directions")
	assert.False(t, s.MemoryInjectEnabled)
	assert.Equal(t, 900, s.MemoryInjectLimit)
	assert.Equal(t, 40, s.MemoryMaxEntries)
	assert.Equal(t, 3, s.MemoryCheckupDays)

	// Explicit null clears provider_id; a wrong type leaves everything alone.
	SelfImprove.Apply(cfg, map[string]any{"self_improve": map[string]any{"provider_id": nil, "model": float64(1)}})
	assert.Nil(t, cfg.SelfImprove.ProviderID)
	assert.Equal(t, "m", cfg.SelfImprove.Model)
	// A patch without this section is a no-op.
	SelfImprove.Apply(cfg, map[string]any{"mail": map[string]any{"enabled": false}})
	assert.Equal(t, "m", cfg.SelfImprove.Model)
}

func TestSelfImprove_Validate(t *testing.T) {
	for _, bad := range []map[string]any{
		{"self_improve": map[string]any{"interval": "5m"}},
		{"self_improve": map[string]any{"interval": "nope"}},
		{"self_improve": map[string]any{"max_duration": "5s"}},
		{"self_improve": map[string]any{"at": "25:00"}},
		{"self_improve": map[string]any{"max_skill_writes": float64(0)}},
		{"self_improve": map[string]any{"max_sessions_per_run": float64(0)}},
		{"self_improve": map[string]any{"promote_min_projects": float64(0)}},
		{"self_improve": map[string]any{"history_keep_versions": float64(0)}},
		{"self_improve": map[string]any{"history_keep_days": float64(0)}},
		{"self_improve": map[string]any{"rejected_keep": float64(0)}},
		{"self_improve": map[string]any{"max_input_tokens": float64(-1)}},
	} {
		assert.Error(t, SelfImprove.Validate(bad), "%v", bad)
	}
	assert.NoError(t, SelfImprove.Validate(map[string]any{"self_improve": map[string]any{"enabled": true}}))
	assert.NoError(t, SelfImprove.Validate(map[string]any{"mail": map[string]any{}}))
}

// TestSelfImprove_PromptRoundTrip: the two editable prompts are ordinary string
// fields, so a PATCH of either must reach the config and an empty value must
// clear it (which is how the UI says "back to the built-in brief").
func TestSelfImprove_PromptRoundTrip(t *testing.T) {
	cfg := &model.Config{}
	patch := map[string]any{"self_improve": map[string]any{
		"analyze_prompt": "只看用户自己说过的话。",
		"write_prompt":   "改技能时少动别的段落。",
	}}
	require.NoError(t, SelfImprove.Validate(patch))
	SelfImprove.Apply(cfg, patch)
	assert.Equal(t, "只看用户自己说过的话。", cfg.SelfImprove.AnalyzePrompt)
	assert.Equal(t, "改技能时少动别的段落。", cfg.SelfImprove.WritePrompt)

	SelfImprove.Apply(cfg, map[string]any{"self_improve": map[string]any{"analyze_prompt": ""}})
	assert.Equal(t, "", cfg.SelfImprove.AnalyzePrompt, "an empty value restores the built-in brief")
	assert.Equal(t, "改技能时少动别的段落。", cfg.SelfImprove.WritePrompt, "the other brief is untouched")
}

// TestSelfImprove_ValidatePromptBound: an unbounded prompt would be paid for on
// every model call the loop makes, so each brief has a hard ceiling.
func TestSelfImprove_ValidatePromptBound(t *testing.T) {
	atLimit := strings.Repeat("字", model.MaxSelfImprovePromptRunes)
	assert.NoError(t, SelfImprove.Validate(map[string]any{"self_improve": map[string]any{"analyze_prompt": atLimit}}))

	tooLong := strings.Repeat("字", model.MaxSelfImprovePromptRunes+1)
	for _, key := range []string{"analyze_prompt", "write_prompt"} {
		err := SelfImprove.Validate(map[string]any{"self_improve": map[string]any{key: tooLong}})
		require.Error(t, err, key)
		assert.Contains(t, err.Error(), "self_improve."+key)
	}
}
