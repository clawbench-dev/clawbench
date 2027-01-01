package model

import (
	"fmt"
	"strings"
)

// DelegationModel is one configured delegation target: a model the built-in
// agent may run a SUB-TASK on (via the task tool's `model` argument), plus the
// user's own condition for when that model should be used.
//
// It is deliberately a plain model + condition pair and nothing else. There is
// no name: the model id itself is what the model passes as `model`, so the two
// cannot drift. A delegation model may be a cheaper model for mechanical work
// OR a stronger one for hard sub-tasks — the direction is the user's condition,
// not a property of this struct.
//
// An entry takes effect only when BOTH fields are non-empty. A half-filled
// entry (a model with no condition, or a condition with no model) is kept on
// the row so the user does not lose their text, but it is NOT offered to the
// model: without a condition the model has no basis to pick it, and picking it
// at random is worse than not having it.
type DelegationModel struct {
	// Model is a model id in the picker form (provider-scoped, "p<id>:<model>"
	// for the built-in agent), so a delegation model can live on a different
	// provider than the agent's own model.
	Model string `json:"model"`
	// Prompt is the user's condition: when this model should be used.
	Prompt string `json:"prompt"`
}

// Effective reports whether this entry is offered to the model.
func (d DelegationModel) Effective() bool {
	return strings.TrimSpace(d.Model) != "" && strings.TrimSpace(d.Prompt) != ""
}

// MaxDelegationPromptRunes bounds one condition text. It reaches the system
// prompt of every turn, so an unbounded paste would eat the context window.
const MaxDelegationPromptRunes = 2000

// NormalizeDelegationModels trims each entry, drops entries with nothing in
// them, and removes duplicate model ids (the first one wins).
func NormalizeDelegationModels(in []DelegationModel) []DelegationModel {
	out := make([]DelegationModel, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, d := range in {
		d.Model = strings.TrimSpace(d.Model)
		d.Prompt = strings.TrimSpace(d.Prompt)
		if d.Model == "" && d.Prompt == "" {
			continue
		}
		if d.Model != "" {
			if seen[d.Model] {
				continue
			}
			seen[d.Model] = true
		}
		out = append(out, d)
	}
	return out
}

// ValidateDelegationModels rejects entries that cannot be stored.
func ValidateDelegationModels(list []DelegationModel) error {
	seen := make(map[string]bool, len(list))
	for i, d := range list {
		if d.Model == "" && d.Prompt == "" {
			continue
		}
		if len([]rune(d.Prompt)) > MaxDelegationPromptRunes {
			return fmt.Errorf("delegation models[%d]: prompt is longer than %d characters", i, MaxDelegationPromptRunes)
		}
		if d.Model != "" {
			if seen[d.Model] {
				return fmt.Errorf("delegation models[%d]: duplicate model %q", i, d.Model)
			}
			seen[d.Model] = true
		}
	}
	return nil
}

// EffectiveDelegationModels returns only the entries that are offered to the
// model (both model and condition present), normalized.
func EffectiveDelegationModels(list []DelegationModel) []DelegationModel {
	out := make([]DelegationModel, 0, len(list))
	for _, d := range NormalizeDelegationModels(list) {
		if d.Effective() {
			out = append(out, d)
		}
	}
	return out
}
