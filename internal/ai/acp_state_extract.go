package ai

import (
	"strconv"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// ---------------------------------------------------------------------------
// ACP state extraction — extract mode/thinking/model/config state from ACP responses
// ---------------------------------------------------------------------------

// extractACPModeState extracts ModeState from an ACP NewSessionResponse.
// Returns nil if no modes are available.
func extractACPModeState(sessResp *acp.NewSessionResponse) *ModeState {
	if sessResp == nil {
		return nil
	}
	return extractModeStateFromModes(sessResp.Modes)
}

// extractACPModeStateFromResume extracts ModeState from a ResumeSessionResponse.
func extractACPModeStateFromResume(resumeResp *acp.ResumeSessionResponse) *ModeState {
	if resumeResp == nil {
		return nil
	}
	return extractModeStateFromModes(resumeResp.Modes)
}

func extractModeStateFromModes(modes *acp.SessionModeState) *ModeState {
	if modes == nil {
		return nil
	}

	modeState := &ModeState{
		CurrentModeID: string(modes.CurrentModeId),
	}

	for _, m := range modes.AvailableModes {
		modeState.AvailableModes = append(modeState.AvailableModes, ModeDef{
			ID:   string(m.Id),
			Name: m.Name,
		})
	}

	if len(modeState.AvailableModes) == 0 && modeState.CurrentModeID == "" {
		return nil
	}

	return modeState
}

// extractACPConfigOptions extracts mode-relevant ConfigOptionState from an ACP NewSessionResponse.
// Returns nil if no mode-relevant config options are available.
func extractACPConfigOptions(sessResp *acp.NewSessionResponse) *ConfigOptionState {
	if sessResp == nil {
		return nil
	}
	return extractConfigOptionsFromOpts(sessResp.ConfigOptions)
}

// extractACPConfigOptionsFromResume extracts mode-relevant ConfigOptionState from a ResumeSessionResponse.
func extractACPConfigOptionsFromResume(resumeResp *acp.ResumeSessionResponse) *ConfigOptionState {
	if resumeResp == nil {
		return nil
	}
	return extractConfigOptionsFromOpts(resumeResp.ConfigOptions)
}

func extractConfigOptionsFromOpts(opts []acp.SessionConfigOption) *ConfigOptionState {
	if len(opts) == 0 {
		return nil
	}

	for _, opt := range opts {
		if opt.Select == nil {
			continue
		}
		sel := opt.Select

		if sel.Category != nil && *sel.Category == acp.SessionConfigOptionCategoryMode {
			configState := &ConfigOptionState{
				ConfigID:  string(sel.Id),
				CurrentID: string(sel.CurrentValue),
			}

			optDef := ConfigOptionDef{
				ID:       string(sel.Id),
				Name:     sel.Name,
				Category: "mode",
			}

			mapACPSelectOptions(sel.Options, &optDef)

			configState.Options = append(configState.Options, optDef)
			return configState
		}
	}

	return nil
}

// selectStateFromConfigState derives a SelectState from a ConfigOptionState
// for the given category. This is the generalized version of
// modeStateFromConfigState and thinkingEffortStateFromConfigState.
// Returns nil if the config state doesn't contain options for the given category.
func selectStateFromConfigState(cs *ConfigOptionState, category string) *SelectState {
	if cs == nil {
		return nil
	}
	for _, opt := range cs.Options {
		if opt.Category != category {
			continue
		}
		sel := &SelectState{
			CurrentID: cs.CurrentID,
			Category:  category,
		}
		for _, v := range opt.Values {
			sel.Available = append(sel.Available, SelectOptionDef(v))
		}
		if len(sel.Available) == 0 && sel.CurrentID == "" {
			return nil
		}
		return sel
	}
	return nil
}

// modeStateFromConfigState derives a ModeState from a ConfigOptionState that
// has Category "mode". This handles ACP v2 agents (like OpenCode) that expose
// modes via ConfigOptions instead of the legacy Modes field.
// Returns nil if the config state doesn't contain mode options.
func modeStateFromConfigState(cs *ConfigOptionState) *ModeState {
	sel := selectStateFromConfigState(cs, "mode")
	if sel == nil {
		return nil
	}
	return sel.ToModeState()
}

// thinkingEffortStateFromConfigState derives a ThinkingEffortState from a
// ConfigOptionState that has Category "thought_level". This handles ACP v2
// agents that expose thinking effort via ConfigOptions. Returns nil if the
// config state doesn't contain thought_level options.
func thinkingEffortStateFromConfigState(cs *ConfigOptionState) *ThinkingEffortState {
	sel := selectStateFromConfigState(cs, "thought_level")
	if sel == nil {
		return nil
	}
	return sel.ToThinkingEffortState()
}

// extractACPThinkingEffort extracts ThinkingEffortState from an ACP NewSessionResponse.
// Looks for config options with Category "thought_level". Returns nil if none found.
func extractACPThinkingEffort(sessResp *acp.NewSessionResponse) *ThinkingEffortState {
	if sessResp == nil {
		return nil
	}
	return extractThinkingEffortFromOpts(sessResp.ConfigOptions)
}

// extractACPThinkingEffortFromResume extracts ThinkingEffortState from a ResumeSessionResponse.
func extractACPThinkingEffortFromResume(resumeResp *acp.ResumeSessionResponse) *ThinkingEffortState {
	if resumeResp == nil {
		return nil
	}
	return extractThinkingEffortFromOpts(resumeResp.ConfigOptions)
}

func extractThinkingEffortFromOpts(opts []acp.SessionConfigOption) *ThinkingEffortState {
	if len(opts) == 0 {
		return nil
	}

	for _, opt := range opts {
		if opt.Select == nil {
			continue
		}
		sel := opt.Select

		if sel.Category != nil && *sel.Category == acp.SessionConfigOptionCategoryThoughtLevel {
			return buildThinkingEffortStateFromSelect(sel)
		}
	}

	return nil
}

// extractACPModelList extracts ModelListState from an ACP NewSessionResponse.
// Looks for config options with Category "model". Returns nil if none found.
func extractACPModelList(sessResp *acp.NewSessionResponse) *ModelListState {
	if sessResp == nil {
		return nil
	}
	return extractModelListFromOpts(sessResp.ConfigOptions)
}

// extractACPModelListFromResume extracts ModelListState from a ResumeSessionResponse.
func extractACPModelListFromResume(resumeResp *acp.ResumeSessionResponse) *ModelListState {
	if resumeResp == nil {
		return nil
	}
	return extractModelListFromOpts(resumeResp.ConfigOptions)
}

// extractACPModeStateFromLoad extracts ModeState from a LoadSessionResponse.
func extractACPModeStateFromLoad(loadResp *acp.LoadSessionResponse) *ModeState {
	if loadResp == nil {
		return nil
	}
	return extractModeStateFromModes(loadResp.Modes)
}

// extractACPConfigOptionsFromLoad extracts mode-relevant ConfigOptionState from a LoadSessionResponse.
func extractACPConfigOptionsFromLoad(loadResp *acp.LoadSessionResponse) *ConfigOptionState {
	if loadResp == nil {
		return nil
	}
	return extractConfigOptionsFromOpts(loadResp.ConfigOptions)
}

// extractACPThinkingEffortFromLoad extracts ThinkingEffortState from a LoadSessionResponse.
func extractACPThinkingEffortFromLoad(loadResp *acp.LoadSessionResponse) *ThinkingEffortState {
	if loadResp == nil {
		return nil
	}
	return extractThinkingEffortFromOpts(loadResp.ConfigOptions)
}

// extractACPModelListFromLoad extracts ModelListState from a LoadSessionResponse.
// The LoadSession path is used for agents that advertise loadSession (e.g. claude
// via claude-agent-acp); its response carries the same ConfigOptions as new/resume.
func extractACPModelListFromLoad(loadResp *acp.LoadSessionResponse) *ModelListState {
	if loadResp == nil {
		return nil
	}
	return extractModelListFromOpts(loadResp.ConfigOptions)
}

func extractModelListFromOpts(opts []acp.SessionConfigOption) *ModelListState {
	if len(opts) == 0 {
		return nil
	}

	for _, opt := range opts {
		if opt.Select == nil {
			continue
		}
		sel := opt.Select

		if sel.Category != nil && *sel.Category == acp.SessionConfigOptionCategoryModel {
			return buildModelListStateFromSelect(sel)
		}
	}

	return nil
}

// buildConfigOptionStateFromSelect builds a ConfigOptionState from an ACP SessionConfigOptionSelect.
func buildConfigOptionStateFromSelect(sel *acp.SessionConfigOptionSelect, category string) *ConfigOptionState {
	configState := &ConfigOptionState{
		ConfigID:  string(sel.Id),
		CurrentID: string(sel.CurrentValue),
	}

	optDef := ConfigOptionDef{
		ID:       string(sel.Id),
		Name:     sel.Name,
		Category: category,
	}

	mapACPSelectOptions(sel.Options, &optDef)
	configState.Options = append(configState.Options, optDef)
	return configState
}

// buildThinkingEffortStateFromSelect builds a ThinkingEffortState from an ACP thought_level config option.
func buildThinkingEffortStateFromSelect(sel *acp.SessionConfigOptionSelect) *ThinkingEffortState {
	state := &ThinkingEffortState{
		ConfigID:  string(sel.Id),
		CurrentID: string(sel.CurrentValue),
	}

	if sel.Options.Ungrouped != nil {
		for _, v := range *sel.Options.Ungrouped {
			state.AvailableLevels = append(state.AvailableLevels, ThinkingEffortDef{
				ID:   string(v.Value),
				Name: v.Name,
			})
		}
	}
	if sel.Options.Grouped != nil {
		for _, g := range *sel.Options.Grouped {
			for _, v := range g.Options {
				state.AvailableLevels = append(state.AvailableLevels, ThinkingEffortDef{
					ID:   string(v.Value),
					Name: v.Name,
				})
			}
		}
	}

	if len(state.AvailableLevels) == 0 && state.CurrentID == "" {
		return nil
	}

	return state
}

// buildModelListStateFromSelect builds a ModelListState from an ACP SessionConfigOptionSelect
// with Category "model". Returns nil if no models are available.
func buildModelListStateFromSelect(sel *acp.SessionConfigOptionSelect) *ModelListState {
	state := &ModelListState{
		ConfigID:       string(sel.Id),
		CurrentModelID: string(sel.CurrentValue),
	}

	options := modelOptionValues(sel)
	// The whole list is known here, so a fill can be checked against it: an id
	// is only completed when the agent really advertises the completed form.
	offered := make(map[string]struct{}, len(options))
	for _, v := range options {
		offered[string(v.Value)] = struct{}{}
	}
	for _, v := range options {
		state.Models = append(state.Models, optionValueModel(v, offered))
	}

	if len(state.Models) == 0 && state.CurrentModelID == "" {
		return nil
	}

	return state
}

// modelOptionValues flattens the select's options (grouped or not) in display
// order.
func modelOptionValues(sel *acp.SessionConfigOptionSelect) []acp.SessionConfigSelectOption {
	var out []acp.SessionConfigSelectOption
	if sel.Options.Ungrouped != nil {
		out = append(out, *sel.Options.Ungrouped...)
	}
	if sel.Options.Grouped != nil {
		for _, g := range *sel.Options.Grouped {
			out = append(out, g.Options...)
		}
	}
	return out
}

// optionValueModel maps one advertised model option to the entry the picker
// renders and the switch sends.
//
// MiniMax Code (mcode) names each model twice — `m:…:<model>:v:` and
// `m:…:<model>:v:thinking` — but rejects the variant-less form on a switch with
// `-32603 Invalid model reasoning` (issue #791). A NEW conversation resolves the
// CLI pin onto whichever option appears first, so ClawBench sent the rejected
// form and every new conversation failed; a resumed one kept working because it
// already ran `…:v:thinking`. Filling the empty variant slot of the advertised
// sibling is therefore required, not cosmetic.
//
// Only an empty slot is filled, and only when the filled id is in `offered`
// (the agent's own list): an id in any other shape is never rewritten, and a
// model the agent lists ONLY in the variant-less form keeps that form. Naming a
// form the agent never offered would make keepUnlistedModel skip the switch and
// leave the session on its previous model without any error.
func optionValueModel(v acp.SessionConfigSelectOption, offered map[string]struct{}) model.AgentModel {
	return model.AgentModel{
		ID:      fillMissingModelVariant(string(v.Value), offered),
		Name:    v.Name,
		Credits: creditsFromOptionMeta(MetaAny(v.Meta)),
	}
}

// fillMissingModelVariant completes an encoded agent-side model id
// (`m:<provider>:<model>:v:<variant>`) whose variant slot is empty, using the
// thinking sibling THE AGENT ADVERTISES. A custom provider name percent-encodes
// its colon, so the `m:` prefix stays literal.
//
// Only the config-option `model` list goes through here (mcode's channel). A
// backend that reports its models through the legacy SessionModelState
// extension keeps its ids verbatim; that path is not known to carry an
// encoder that needs a variant.
func fillMissingModelVariant(id string, offered map[string]struct{}) string {
	const slot = ":v:"
	if !strings.HasPrefix(id, "m:") || !strings.HasSuffix(id, slot) {
		return id
	}
	filled := id + defaultModelVariant
	if _, ok := offered[filled]; !ok {
		return id
	}
	return filled
}

// defaultModelVariant is the variant an encoded id with an empty slot is filled
// with. See optionValueModel.
const defaultModelVariant = "thinking"

// creditsFromOptionMeta reads a model's billing multiplier out of an ACP
// config-option value's extension bag.
//
// CodeBuddy reports the list twice — as a `model` config option and as the
// legacy `models` extension — and only the extension carries `_meta.credits`.
// This covers agents that put it on the config option as well; the
// extension-only case is filled in by ACPConn.mergeCachedModelCredits.
func creditsFromOptionMeta(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	s, ok := meta["credits"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// buildSelectStateFromACPSelect builds a SelectState from an ACP SessionConfigOptionSelect
// for the given category. Returns an empty SelectState if no options or current value
// are available. Handles both Ungrouped and Grouped option layouts (flattens groups).
func buildSelectStateFromACPSelect(sel *acp.SessionConfigOptionSelect, category string) SelectState {
	s := SelectState{
		CurrentID: string(sel.CurrentValue),
		Category:  category,
	}

	if sel.Options.Ungrouped != nil {
		for _, v := range *sel.Options.Ungrouped {
			s.Available = append(s.Available, SelectOptionDef{
				ID:   string(v.Value),
				Name: v.Name,
			})
		}
	}
	if sel.Options.Grouped != nil {
		for _, g := range *sel.Options.Grouped {
			for _, v := range g.Options {
				s.Available = append(s.Available, SelectOptionDef{
					ID:   string(v.Value),
					Name: v.Name,
				})
			}
		}
	}

	return s
}

// mapACPSelectOptions extracts ConfigOptionValue entries from ACP SessionConfigSelectOptions.
func mapACPSelectOptions(opts acp.SessionConfigSelectOptions, optDef *ConfigOptionDef) {
	if opts.Ungrouped != nil {
		for _, v := range *opts.Ungrouped {
			optDef.Values = append(optDef.Values, ConfigOptionValue{
				ID:   string(v.Value),
				Name: v.Name,
			})
		}
	}
	if opts.Grouped != nil {
		for _, g := range *opts.Grouped {
			for _, v := range g.Options {
				optDef.Values = append(optDef.Values, ConfigOptionValue{
					ID:   string(v.Value),
					Name: v.Name,
				})
			}
		}
	}
}

// wellKnownConfigCategories are the config-option categories ClawBench has
// dedicated plumbing for (mode chips, thinking-effort chips, the model list).
// Every OTHER select option an agent advertises is surfaced generically as an
// ExtraConfigOption so the UI can render it without new backend code — the
// first real case is codex-acp's "Fast mode" (category "model_config", issue
// #634).
func isWellKnownConfigCategory(category string) bool {
	switch category {
	case string(acp.SessionConfigOptionCategoryMode),
		string(acp.SessionConfigOptionCategoryModel),
		string(acp.SessionConfigOptionCategoryThoughtLevel):
		return true
	}
	return false
}

// extractExtraConfigOptions returns the generic select options from a session
// response: every select whose category is not one of the well-known three and
// that actually offers values. The result is session-scoped (codex only
// advertises Fast mode for models that support it), so callers must keep it on
// the connection, never in the agent-level capability registry.
func extractExtraConfigOptions(opts []acp.SessionConfigOption) []ExtraConfigOption {
	var extras []ExtraConfigOption
	for _, opt := range opts {
		if opt.Boolean != nil {
			if extra, ok := extraBooleanConfigOption(opt.Boolean); ok {
				extras = append(extras, extra)
			}
			continue
		}
		if opt.Select == nil {
			continue
		}
		sel := opt.Select
		category := ""
		if sel.Category != nil {
			category = string(*sel.Category)
		}
		if category == "" || isWellKnownConfigCategory(category) {
			continue
		}
		extra := ExtraConfigOption{
			ConfigID:  string(sel.Id),
			Name:      sel.Name,
			Category:  category,
			Type:      "select",
			CurrentID: string(sel.CurrentValue),
		}
		if sel.Description != nil {
			extra.Description = *sel.Description
		}
		def := ConfigOptionDef{}
		mapACPSelectOptions(sel.Options, &def)
		extra.Values = def.Values
		if len(extra.Values) == 0 {
			continue
		}
		extras = append(extras, extra)
	}
	return extras
}

// extraBooleanConfigOption converts an agent-advertised boolean option.
//
// A boolean has no value list: the card renders On/Off from the type, and
// CurrentID is the string form the rest of the config path (dedup, session
// cache, HTTP body) already uses. Keeping it a string means the existing
// `configOptions` API does not need a second value type.
func extraBooleanConfigOption(opt *acp.SessionConfigOptionBoolean) (ExtraConfigOption, bool) {
	if opt == nil || opt.Id == "" {
		return ExtraConfigOption{}, false
	}
	category := ""
	if opt.Category != nil {
		category = string(*opt.Category)
	}
	if isWellKnownConfigCategory(category) {
		return ExtraConfigOption{}, false
	}
	extra := ExtraConfigOption{
		ConfigID:  string(opt.Id),
		Name:      opt.Name,
		Category:  category,
		Type:      "boolean",
		CurrentID: strconv.FormatBool(opt.CurrentValue),
	}
	if opt.Description != nil {
		extra.Description = *opt.Description
	}
	return extra, true
}
