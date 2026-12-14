package config

import (
	"fmt"
	"time"

	"clawbench/internal/model"
)

// SelfImprove 的配置声明。
//
// 零值 = 全关（enabled 默认 false）。这里只填“缺键时的默认值”和可改字段；
// 真正的调度与写入逻辑在 internal/selfimprove。
var SelfImprove = &Feature{
	ID: "self_improve",
	// Plugin is the registry ID (also the dock tab id and the frontend
	// directory). It differs from the config section on purpose: the tab is
	// "selfimprove", the YAML section is "self_improve".
	Plugin: "selfimprove",
	Fields: map[string]bool{
		"self_improve.enabled":               true,
		"self_improve.interval":              true,
		"self_improve.at":                    true,
		"self_improve.max_duration":          true,
		"self_improve.catch_up":              true,
		"self_improve.provider_id":           true,
		"self_improve.model":                 true,
		"self_improve.max_input_tokens":      true,
		"self_improve.max_skill_writes":      true,
		"self_improve.allow_create_skill":    true,
		"self_improve.allow_cross_project":   true,
		"self_improve.allow_promote_global":  true,
		"self_improve.promote_min_projects":  true,
		"self_improve.inject_managed_only":   true,
		"self_improve.inject_pinned":         true,
		"self_improve.log_reads":             true,
		"self_improve.apply_on_timer":        true,
		"self_improve.history_keep_versions": true,
		"self_improve.history_keep_days":     true,
		"self_improve.rejected_keep":         true,
		"self_improve.max_sessions_per_run":  true,
		"self_improve.project_context":       true,
		"self_improve.memory_inject_enabled": true,
		"self_improve.memory_inject_limit":   true,
		"self_improve.memory_max_entries":    true,
		"self_improve.memory_checkup_days":   true,
		"self_improve.analyze_prompt":        true,
		"self_improve.write_prompt":          true,
	},
	Validate: validateSelfImprove,
	Defaults: defaultSelfImprove,
	Apply:    applySelfImprove,
}

// validateSelfImprove rejects values that would make the loop silently inert
// (an unparseable "at" means it never fires) or unbounded (0 versions).
func validateSelfImprove(patch map[string]any) error {
	cfg, ok := section(patch, "self_improve")
	if !ok {
		return nil
	}
	if v, ok := cfg["interval"].(string); ok {
		if d, err := time.ParseDuration(v); err != nil || d < time.Hour {
			return fmt.Errorf("self_improve.interval must be a duration >= 1h")
		}
	}
	if v, ok := cfg["max_duration"].(string); ok {
		if d, err := time.ParseDuration(v); err != nil || d < time.Minute {
			return fmt.Errorf("self_improve.max_duration must be a duration >= 1m")
		}
	}
	if v, ok := cfg["at"].(string); ok {
		if _, err := time.Parse("15:04", v); err != nil {
			return fmt.Errorf("self_improve.at must be HH:MM")
		}
	}
	for _, key := range []string{"max_skill_writes", "max_sessions_per_run", "promote_min_projects", "history_keep_versions", "history_keep_days", "rejected_keep"} {
		if v, ok := cfg[key].(float64); ok && v < 1 {
			return fmt.Errorf("self_improve.%s must be >= 1", key)
		}
	}
	if v, ok := cfg["max_input_tokens"].(float64); ok && v < 0 {
		return fmt.Errorf("self_improve.max_input_tokens must be >= 0")
	}
	return validateSelfImprovePrompts(cfg)
}

// validateSelfImprovePrompts checks the two user-editable briefs.
//
// They live in their own function because each is spliced into every model
// call the loop makes, so an unbounded value would be paid for on every
// session and push the conversation out of the model's context. 20000 runes is
// far past any sane brief and still a bound; an empty value (the default) means
// "use the built-in one". Split out to keep validateSelfImprove's branch count
// under the project's complexity ceiling.
func validateSelfImprovePrompts(cfg map[string]any) error {
	for _, key := range []string{"analyze_prompt", "write_prompt"} {
		if v, ok := cfg[key].(string); ok && len([]rune(v)) > model.MaxSelfImprovePromptRunes {
			return fmt.Errorf("self_improve.%s must be at most %d characters", key, model.MaxSelfImprovePromptRunes)
		}
	}
	return nil
}

func applySelfImprove(cfg *model.Config, patch map[string]any) {
	m, ok := section(patch, "self_improve")
	if !ok {
		return
	}
	applyStringFields(&cfg.SelfImprove, m)
	applyBoolFields(&cfg.SelfImprove, m)
	applyIntFields(&cfg.SelfImprove, m)
	// provider_id is the one nullable field: an explicit null clears it, a
	// number sets it, anything else leaves it alone.
	if v, has := m["provider_id"]; has {
		if f, ok := v.(float64); ok {
			id := int64(f)
			cfg.SelfImprove.ProviderID = &id
		} else if v == nil {
			cfg.SelfImprove.ProviderID = nil
		}
	}
}

type stringField struct {
	key string
	dst *string
}

type boolField struct {
	key string
	dst *bool
}

type intField struct {
	key string
	dst *int
}

// applyStringFields writes every present string value. The field tables keep
// the type dispatch in one place instead of one if per key.
func applyStringFields(s *model.SelfImproveConfig, m map[string]any) {
	for _, f := range []stringField{
		{"interval", &s.Interval},
		{"at", &s.At},
		{"max_duration", &s.MaxDuration},
		{"model", &s.Model},
		{"analyze_prompt", &s.AnalyzePrompt},
		{"write_prompt", &s.WritePrompt},
	} {
		if v, ok := m[f.key].(string); ok {
			*f.dst = v
		}
	}
}

func applyBoolFields(s *model.SelfImproveConfig, m map[string]any) {
	for _, f := range []boolField{
		{"enabled", &s.Enabled},
		{"catch_up", &s.CatchUp},
		{"allow_create_skill", &s.AllowCreateSkill},
		{"allow_cross_project", &s.AllowCrossProject},
		{"allow_promote_global", &s.AllowPromoteGlobal},
		{"inject_managed_only", &s.InjectManagedOnly},
		{"inject_pinned", &s.InjectPinned},
		{"project_context", &s.ProjectContext},
		{"log_reads", &s.LogReads},
		{"apply_on_timer", &s.ApplyOnTimer},
		{"memory_inject_enabled", &s.MemoryInjectEnabled},
	} {
		if v, ok := m[f.key].(bool); ok {
			*f.dst = v
		}
	}
}

func applyIntFields(s *model.SelfImproveConfig, m map[string]any) {
	for _, f := range []intField{
		{"max_input_tokens", &s.MaxInputTokens},
		{"max_skill_writes", &s.MaxSkillWrites},
		{"promote_min_projects", &s.PromoteMinProjects},
		{"history_keep_versions", &s.HistoryKeepVersions},
		{"history_keep_days", &s.HistoryKeepDays},
		{"rejected_keep", &s.RejectedKeep},
		{"max_sessions_per_run", &s.MaxSessionsPerRun},
		{"memory_inject_limit", &s.MemoryInjectLimit},
		{"memory_max_entries", &s.MemoryMaxEntries},
		{"memory_checkup_days", &s.MemoryCheckupDays},
	} {
		if v, ok := m[f.key].(float64); ok {
			*f.dst = int(v)
		}
	}
}

// defaultSelfImprove fills the documented defaults. Presence matters for the
// bools: an explicit false is the user switching a sub-switch off and must
// survive an upgrade.
func defaultSelfImprove(cfg *model.Config, present func(string) bool) {
	s := &cfg.SelfImprove
	for _, f := range []struct {
		key string
		dst *string
		def string
	}{
		{"", &s.Interval, "24h"},
		{"", &s.At, "03:00"},
		{"", &s.MaxDuration, "30m"},
	} {
		if *f.dst == "" {
			*f.dst = f.def
		}
	}
	// Presence matters for the bools: an explicit false is the user switching a
	// sub-switch off and must survive an upgrade. Enabled is NOT here: it is
	// the one default that is off (zero value = 全关), so a missing key leaves
	// it false by itself.
	for _, f := range []struct {
		key string
		dst *bool
	}{
		{"self_improve.catch_up", &s.CatchUp},
		{"self_improve.memory_inject_enabled", &s.MemoryInjectEnabled},
		{"self_improve.inject_managed_only", &s.InjectManagedOnly},
		{"self_improve.inject_pinned", &s.InjectPinned},
		{"self_improve.project_context", &s.ProjectContext},
		{"self_improve.log_reads", &s.LogReads},
		{"self_improve.apply_on_timer", &s.ApplyOnTimer},
	} {
		if !present(f.key) {
			*f.dst = true
		}
	}
	for _, f := range []struct {
		dst *int
		def int
	}{
		{&s.MaxSkillWrites, 5},
		{&s.MaxSessionsPerRun, 20},
		{&s.MemoryInjectLimit, 1500},
		{&s.MemoryMaxEntries, 100},
		{&s.MemoryCheckupDays, 7},
		{&s.PromoteMinProjects, 2},
		{&s.HistoryKeepVersions, 20},
		{&s.HistoryKeepDays, 30},
		{&s.RejectedKeep, 200},
	} {
		if *f.dst <= 0 {
			*f.dst = f.def
		}
	}
	if s.MaxInputTokens < 0 {
		s.MaxInputTokens = 0
	}
}
