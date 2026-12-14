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
		"self_improve.min_drafts":            true,
		"self_improve.allow_create_skill":    true,
		"self_improve.allow_edit_agents_md":  true,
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
	for _, key := range []string{"max_skill_writes", "min_drafts", "promote_min_projects", "history_keep_versions", "history_keep_days", "rejected_keep"} {
		if v, ok := cfg[key].(float64); ok && v < 1 {
			return fmt.Errorf("self_improve.%s must be >= 1", key)
		}
	}
	if v, ok := cfg["max_input_tokens"].(float64); ok && v < 0 {
		return fmt.Errorf("self_improve.max_input_tokens must be >= 0")
	}
	return nil
}

func applySelfImprove(cfg *model.Config, patch map[string]any) {
	m, ok := section(patch, "self_improve")
	if !ok {
		return
	}
	s := &cfg.SelfImprove
	if v, ok := m["enabled"].(bool); ok {
		s.Enabled = v
	}
	if v, ok := m["interval"].(string); ok {
		s.Interval = v
	}
	if v, ok := m["at"].(string); ok {
		s.At = v
	}
	if v, ok := m["max_duration"].(string); ok {
		s.MaxDuration = v
	}
	if v, ok := m["catch_up"].(bool); ok {
		s.CatchUp = v
	}
	if v, ok := m["provider_id"].(float64); ok {
		id := int64(v)
		s.ProviderID = &id
	} else if v, ok := m["provider_id"]; ok && v == nil {
		s.ProviderID = nil
	}
	if v, ok := m["model"].(string); ok {
		s.Model = v
	}
	if v, ok := m["max_input_tokens"].(float64); ok {
		s.MaxInputTokens = int(v)
	}
	if v, ok := m["max_skill_writes"].(float64); ok {
		s.MaxSkillWrites = int(v)
	}
	if v, ok := m["min_drafts"].(float64); ok {
		s.MinDrafts = int(v)
	}
	if v, ok := m["allow_create_skill"].(bool); ok {
		s.AllowCreateSkill = v
	}
	if v, ok := m["allow_edit_agents_md"].(bool); ok {
		s.AllowEditAgentsMD = v
	}
	if v, ok := m["allow_cross_project"].(bool); ok {
		s.AllowCrossProject = v
	}
	if v, ok := m["allow_promote_global"].(bool); ok {
		s.AllowPromoteGlobal = v
	}
	if v, ok := m["promote_min_projects"].(float64); ok {
		s.PromoteMinProjects = int(v)
	}
	if v, ok := m["inject_managed_only"].(bool); ok {
		s.InjectManagedOnly = v
	}
	if v, ok := m["inject_pinned"].(bool); ok {
		s.InjectPinned = v
	}
	if v, ok := m["log_reads"].(bool); ok {
		s.LogReads = v
	}
	if v, ok := m["apply_on_timer"].(bool); ok {
		s.ApplyOnTimer = v
	}
	if v, ok := m["history_keep_versions"].(float64); ok {
		s.HistoryKeepVersions = int(v)
	}
	if v, ok := m["history_keep_days"].(float64); ok {
		s.HistoryKeepDays = int(v)
	}
	if v, ok := m["rejected_keep"].(float64); ok {
		s.RejectedKeep = int(v)
	}
}

// defaultSelfImprove fills the documented defaults. Presence matters for the
// bools: an explicit false is the user switching a sub-switch off and must
// survive an upgrade.
func defaultSelfImprove(cfg *model.Config, present func(string) bool) {
	s := &cfg.SelfImprove
	if !present("self_improve.enabled") {
		s.Enabled = false
	}
	if s.Interval == "" {
		s.Interval = "24h"
	}
	if s.At == "" {
		s.At = "03:00"
	}
	if s.MaxDuration == "" {
		s.MaxDuration = "30m"
	}
	if !present("self_improve.catch_up") {
		s.CatchUp = true
	}
	if s.MaxSkillWrites <= 0 {
		s.MaxSkillWrites = 5
	}
	if s.MaxSessionsPerRun <= 0 {
		s.MaxSessionsPerRun = 20
	}
	if !present("self_improve.memory_inject_enabled") {
		s.MemoryInjectEnabled = true
	}
	if s.MemoryInjectLimit <= 0 {
		s.MemoryInjectLimit = 1500
	}
	if s.MemoryMaxEntries <= 0 {
		s.MemoryMaxEntries = 100
	}
	if s.MemoryCheckupDays <= 0 {
		s.MemoryCheckupDays = 7
	}
	if s.MinDrafts <= 0 {
		s.MinDrafts = 3
	}
	if !present("self_improve.inject_managed_only") {
		s.InjectManagedOnly = true
	}
	if !present("self_improve.inject_pinned") {
		s.InjectPinned = true
	}
	if !present("self_improve.log_reads") {
		s.LogReads = true
	}
	if !present("self_improve.apply_on_timer") {
		s.ApplyOnTimer = true
	}
	if s.PromoteMinProjects <= 0 {
		s.PromoteMinProjects = 2
	}
	if s.HistoryKeepVersions <= 0 {
		s.HistoryKeepVersions = 20
	}
	if s.HistoryKeepDays <= 0 {
		s.HistoryKeepDays = 30
	}
	if s.RejectedKeep <= 0 {
		s.RejectedKeep = 200
	}
	if s.MaxInputTokens < 0 {
		s.MaxInputTokens = 0
	}
}
