package dingtalk

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// Public interaction card template shared by ask questions and approvals —
// the same template the official Qoder DingTalk channel plugin uses. cfg
// CardTemplateID / ApprovalCardTemplateID stay empty to use it; setting one
// switches that card family back to a self-built template (legacy q0..qN /
// b1..b4 contract). Contract: docs/spec/features/dingtalk-interactive.md.
const publicInteractionTemplateID = "c2a6355b-9724-4f7e-9653-d33fcb3311bb.schema"

const (
	// askSubmitActionID is the single form-submit action of the public ask card.
	askSubmitActionID = "question:0:submitAll"
	// approvalFormActionID is the single form-submit action of the public approval card.
	approvalFormActionID = "permission:form"
	// publicAnswerBudgetRunes bounds the submitted-answer summary rows of the
	// terminal ask card (same 1800-byte budget as the plugin).
	publicAnswerBudgetRunes = 1800
)

// publicFormParams builds the formCard variable map (all string values, as
// DingTalk cardParamMap requires).
func publicFormParams(questionID, title, desc, cardStatus, btnText, formJSON string) map[string]string {
	return map[string]string{
		"question_id":    questionID,
		"question_title": title,
		"question_desc":  desc,
		"card_status":    cardStatus,
		"form_btn_text":  btnText,
		"form":           formJSON,
	}
}

func publicEmptyFormJSON() string {
	return `{"fields":[]}`
}

func jsonFields(fields []map[string]any) string {
	raw, err := json.Marshal(map[string]any{"fields": fields})
	if err != nil {
		return publicEmptyFormJSON()
	}
	return string(raw)
}

// isUserCancel reports the public template's cancel-button callback: the
// button submits the same action id with user_cancel=true in params.
func isUserCancel(params map[string]any) bool {
	switch v := params["user_cancel"].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// publicSuspiciousKeys mirror the plugin's callbackAction rejection list: a
// callback carrying any of these params keys is not a trustworthy form submit.
var publicSuspiciousKeys = []string{
	"choice", "actionId", "operation", "version", "token", "sessionId", "turnId",
}

// publicCallbackAction validates one card callback the way the official
// plugin does: exactly one action id, no suspicious params keys. It returns
// the action id plus the form payload (object or JSON string, normalized).
// ok=false means the callback must be ignored / treated as invalid.
func publicCallbackAction(actionIDs []string, params map[string]any) (id string, form map[string]any, ok bool) {
	if len(actionIDs) != 1 || actionIDs[0] == "" || params == nil {
		return "", nil, false
	}
	for _, key := range publicSuspiciousKeys {
		if _, bad := params[key]; bad {
			return "", nil, false
		}
	}
	switch v := params["form"].(type) {
	case nil:
		form = map[string]any{}
	case map[string]any:
		form = v
	case string:
		var parsed map[string]any
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return "", nil, false
		}
		form = parsed
	default:
		return "", nil, false
	}
	return actionIDs[0], form, true
}

func publicFormString(form map[string]any, key string) string {
	if v, ok := form[key].(string); ok {
		return strings.TrimSpace(v)
	}
	if v, ok := form[key].(float64); ok {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// ---- ask question cards ----

// publicAskFormJSON renders the two-field-per-question form (qN_choice +
// qN_custom) the public template expects.
func publicAskFormJSON(questions []model.AskQuestionCard) string {
	fields := make([]map[string]any, 0, 2*len(questions))
	for i, q := range questions {
		label := fmt.Sprintf("%d. %s", i+1, q.Question)
		if len(q.Options) > 0 {
			options := make([]map[string]string, 0, len(q.Options)+1)
			for j, opt := range q.Options {
				options = append(options, map[string]string{
					"value": fmt.Sprintf("option_%d", j),
					"text":  optionDisplayText(opt),
				})
			}
			choice := map[string]any{
				"name":     fmt.Sprintf("q%d_choice", i),
				"label":    label,
				"required": false,
			}
			if q.MultiSelect {
				choice["type"] = "MULTI_SELECT"
				choice["options"] = options
				choice["defaultValue"] = map[string]any{"index": []int{}, "value": []string{}}
			} else {
				// No synthetic "其他" option: the free-text field below the
				// dropdown is always visible, so a different answer is typed
				// directly. An extra option only creates a selectable value
				// whose submission is empty unless that field is filled.
				choice["type"] = "SELECT"
				// DingTalk's native SELECT has no clear control: once a value is
				// picked the user cannot go back to "nothing selected". A leading
				// empty option gives them a way to undo a mis-tap; it parses as
				// "no choice" (choiceValueEmpty), so the text field is used.
				options = append([]map[string]string{{
					"value": "",
					"text":  common.T("PushAskCardNoSelection"),
				}}, options...)
				choice["options"] = options
			}
			fields = append(fields, choice)
			// This field belongs to the dropdown directly above it; repeating
			// the question number makes two fields look like two questions.
			label = common.T(customLabelKey(q))
		}
		fields = append(fields, publicAskCustomField(i, q, label))
	}
	return jsonFields(fields)
}

func customLabelKey(q model.AskQuestionCard) string {
	if q.MultiSelect && len(q.Options) > 0 {
		return "PushAskCardExtra"
	}
	// The free-text field is always visible: a single-select dropdown may not
	// contain the user's answer, so they need a place to type it without first
	// hunting for an "Other" option to reveal a hidden field.
	return "PushAskCardInput"
}

func publicAskCustomField(i int, q model.AskQuestionCard, label string) map[string]any {
	return map[string]any{
		"name":         fmt.Sprintf("q%d_custom", i),
		"type":         "TEXT",
		"label":        label,
		"required":     false,
		"placeholder":  common.T("PushAskCardInput"),
		"defaultValue": "",
		"hidden":       false,
	}
}

func optionDisplayText(opt model.AskQuestionOption) string {
	if opt.Description != "" && opt.Description != opt.Label {
		return opt.Label + " — " + opt.Description
	}
	return opt.Label
}

func askDescriptionsMarkdown(questions []model.AskQuestionCard) string {
	blocks := make([]string, 0, len(questions))
	for i, q := range questions {
		lines := []string{fmt.Sprintf("%d. %s", i+1, q.Question)}
		for _, opt := range q.Options {
			if opt.Description != "" && opt.Description != opt.Label {
				lines = append(lines, "- "+optionDisplayText(opt))
			}
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return strings.Join(blocks, "\n\n")
}

// hasMultiSelectQuestion reports whether any question on the card accepts more
// than one option. One shared card can hold q0..qN questions of mixed kinds, so
// the hint must describe the whole card, not just the first question.
func hasMultiSelectQuestion(questions []model.AskQuestionCard) bool {
	for _, q := range questions {
		if q.MultiSelect {
			return true
		}
	}
	return false
}

// publicAskPendingParams renders the active ask card. All questions live on
// this one card (Qoder's public form mode, q0..qN + submitAll), so the
// description states the question count up front and adds the multi-select
// hint whenever ANY question is multi-select.
func publicAskPendingParams(heading string, questions []model.AskQuestionCard) map[string]string {
	desc := askDescriptionsMarkdown(questions)
	if len(questions) > 1 {
		desc = common.T("PushAskCardCount", map[string]any{common.TemplateCount: len(questions)}) + "\n\n" + desc
	}
	desc += "\n\n" + common.T("PushAskCardHint")
	if hasMultiSelectQuestion(questions) {
		desc += "\n\n" + common.T("PushAskMultiHint")
	}
	desc += "\n\n" + common.T("PushAskCardCancelNotice")
	params := publicFormParams(askSubmitActionID, common.T("PushAskCardTitle"), desc,
		"pending", common.T("PushAskCardSubmitAll"), publicAskFormJSON(questions))
	params["lastMessage"] = heading + " · " + common.T("PushAskTitle")
	return params
}

// publicAskSubmittedParams renders the terminal (answered) ask card: the
// question rows become a "your answer" summary table.
func publicAskSubmittedParams(questions []model.AskQuestionCard, answer string) map[string]string {
	statusText := common.T("PushAnswerSubmitted", map[string]any{"Name": displayNameOfManager()})
	// One compact line, answers inline after the label. The old shape put a bare
	// a bare "your answer" line followed by a question row and a Markdown bullet list, and
	// on the phone that tail rendered as nothing — the receipt looked like the
	// answer had been lost. Plain inline text cannot be swallowed that way.
	answers := make([]string, 0, len(questions))
	for i := range questions {
		if ans := inlineAnswer(answerRowsForQuestion(answer, i)); ans != "" {
			answers = append(answers, ans)
		}
	}
	if len(answers) == 0 && strings.TrimSpace(answer) != "" {
		answers = append(answers, inlineAnswer(answer))
	}
	summary := strings.Join(answers, common.T("PushAnswerSummarySep"))
	if len(answers) > 1 {
		numbered := make([]string, 0, len(answers))
		for i, a := range answers {
			numbered = append(numbered, fmt.Sprintf("%d. %s", i+1, a))
		}
		summary = "\n" + strings.Join(numbered, "\n")
	}
	desc := statusText + "\n" + common.T("PushAnswerTitle") + common.T("PushAnswerTitleSep") + summary
	params := publicFormParams("readonly", common.T("PushAskCardTitle"), desc,
		"submitted", statusText, publicEmptyFormJSON())
	params["lastMessage"] = statusText
	return params
}

// publicAskOtherNeedsText reports whether the user picked "其他"/"Other" but
// left the free-text field empty — the one validation error a generic "please
// choose an option" hint does not explain.
func publicAskOtherNeedsText(questions []model.AskQuestionCard, form map[string]any) bool {
	for i, q := range questions {
		if q.MultiSelect {
			continue
		}
		value, ok := singleChoiceValue(form[fmt.Sprintf("q%d_choice", i)])
		if ok && value == "other" && strings.TrimSpace(publicFormString(form, fmt.Sprintf("q%d_custom", i))) == "" {
			return true
		}
	}
	return false
}

// publicAskResolvedParams locks a question card whose request is already gone
// (answered elsewhere, cancelled, expired, or a stale card someone taps again).
// Qoder shows `interactionResolved` in the same chip instead of leaving a
// form that looks answerable and silently drops the click.
func publicAskResolvedParams() map[string]string {
	return publicAskTerminalParams("expired", common.T("PushAskCardResolved"))
}

// publicAskChangedParams locks a card the clicker was answering after the
// question changed under them (a newer card superseded it). Qoder's
// `interactionChanged` tells them to answer the latest prompt; leaving the
// stale form live would accept an answer to a question nobody is asking.
func publicAskChangedParams() map[string]string {
	return publicAskTerminalParams("expired", common.T("PushInteractionChanged"))
}

// publicAskTerminalParams is the single terminal shape for ask cards: the chip
// leaves "pending", the form becomes "readonly" with no fields, and the body
// carries the status text. Every resolved path must use one of these so a
// delayed tap can never re-submit an answer (Qoder's locked-card rule).
func publicAskTerminalParams(cardStatus, statusText string) map[string]string {
	params := publicFormParams("readonly", common.T("PushAskCardTitle"), statusText,
		cardStatus, statusText, publicEmptyFormJSON())
	params["lastMessage"] = statusText
	return params
}

// inlineAnswer flattens one answer block into a single card line: bullets become
// comma-separated items and stray blank lines disappear, so the receipt stays one
// readable line per question.
func inlineAnswer(ans string) string {
	lines := strings.Split(strings.TrimSpace(ans), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if line == "" {
			continue
		}
		parts = append(parts, line)
	}
	return strings.Join(parts, common.T("PushAnswerListSep"))
}

// answerRowsForQuestion extracts one question's bullet block from the joined
// answer (questions separated by a blank line, same format as the desktop).
func answerRowsForQuestion(answer string, i int) string {
	parts := strings.Split(answer, "\n\n")
	if i < len(parts) {
		return parts[i]
	}
	return ""
}

// parsePublicAskForm maps the qN_choice/qN_custom submit values back to the
// desktop "- option" answer format. A selected option and the typed qN_custom
// text are BOTH kept — the web card submits its supplementary note alongside
// the picked options, and silently dropping the note just because the user
// also picked one was the old divergence. invalid reports a malformed payload
// (unparseable choice, out-of-range option) that must keep the card pending.
func parsePublicAskForm(questions []model.AskQuestionCard, form map[string]any) (answer string, invalid bool) {
	var blocks []string
	for i, q := range questions {
		custom := publicFormString(form, fmt.Sprintf("q%d_custom", i))
		choiceVal := form[fmt.Sprintf("q%d_choice", i)]
		if choiceValueEmpty(choiceVal) {
			// The free-text field is visible on every question. If the user
			// typed an answer there and left the dropdown alone (no option
			// matched), submit the text — even when options were offered.
			if custom != "" {
				blocks = append(blocks, "- "+custom)
			}
			continue
		}
		if q.MultiSelect {
			values, ok := multiChoiceValues(choiceVal)
			if !ok {
				invalid = true
				continue
			}
			var labels []string
			for _, v := range values {
				idx, ok := optionIndexFromValue(v, len(q.Options))
				if !ok {
					invalid = true
					continue
				}
				labels = append(labels, "- "+q.Options[idx].Label)
			}
			if len(labels) == 0 {
				if custom != "" {
					labels = []string{"- " + custom}
				}
			} else if custom != "" {
				// Same rule as the web card: the note is an extra paragraph
				// after the picked options, never a replacement for them. A
				// single newline keeps this question one block, so the
				// terminal card's per-question summary still lines up.
				labels = append(labels, custom)
			}
			if len(labels) > 0 {
				blocks = append(blocks, strings.Join(labels, "\n"))
			}
			continue
		}
		value, ok := singleChoiceValue(choiceVal)
		if !ok {
			invalid = true
			continue
		}
		switch {
		case value == "other":
			if custom != "" {
				blocks = append(blocks, "- "+custom)
			}
		default:
			idx, ok := optionIndexFromValue(value, len(q.Options))
			if !ok {
				invalid = true
				continue
			}
			block := "- " + q.Options[idx].Label
			if custom != "" {
				// Both are the user's answer (web-card parity): the picked
				// option is not a licence to discard the typed note.
				block += "\n" + custom
			}
			blocks = append(blocks, block)
		}
	}
	return strings.Join(blocks, "\n\n"), invalid
}

// choiceValueEmpty reports the shapes DingTalk sends for a SELECT/MULTI_SELECT
// left at 请选择: an absent key, an empty string, a {index,value} map whose
// value is empty, or an empty value array. Treating any of these as a real
// choice marks the form invalid and silently strands a typed qN_custom answer
// (the card stays pending, so it looks like the submit button does nothing).
func choiceValueEmpty(raw any) bool {
	switch v := raw.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case map[string]any:
		switch val := v["value"].(type) {
		case nil:
			return true
		case string:
			return strings.TrimSpace(val) == ""
		case []any:
			return len(val) == 0
		case []string:
			return len(val) == 0
		}
	case []any:
		return len(v) == 0
	case []string:
		return len(v) == 0
	}
	return false
}

// singleChoiceValue reads the public SELECT callback shape {index, value} or a
// bare option value string.
func singleChoiceValue(raw any) (string, bool) {
	switch v := raw.(type) {
	case string:
		return v, true
	case map[string]any:
		s, ok := v["value"].(string)
		return s, ok
	}
	return "", false
}

// multiChoiceValues reads the public MULTI_SELECT callback shape: a value
// string array, or {index, value:[...]}.
func multiChoiceValues(raw any) ([]string, bool) {
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case []string:
		return v, true
	case map[string]any:
		switch val := v["value"].(type) {
		case []any:
			return multiChoiceValues(val)
		case []string:
			return val, true
		case string:
			return []string{val}, true
		}
	case string:
		var arr []any
		if json.Unmarshal([]byte(v), &arr) == nil {
			return multiChoiceValues(arr)
		}
	}
	return nil, false
}

func optionIndexFromValue(value string, count int) (int, bool) {
	if !strings.HasPrefix(value, "option_") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(value, "option_"))
	if err != nil || n < 0 || n >= count {
		return 0, false
	}
	return n, true
}

// ---- approval cards ----

// approvalDescriptions flattens the permission detail into the card body text
// (the public template renders one markdown variable, not per-field slots).
func approvalDescriptions(req common.PermissionRequest) string {
	command, filePath := permissionCommandFile(req.ToolInput)
	lines := []string{common.T("PushApprovalIntro")}
	if req.ToolName != "" {
		lines = append(lines, common.T("PushLabelAction")+": "+req.ToolName)
	}
	if command != "" {
		lines = append(lines, common.T("PushLabelCommand")+": "+command)
	}
	if filePath != "" {
		lines = append(lines, common.T("PushLabelFile")+": "+filePath)
	}
	lines = append(lines, common.T("PushApprovalRisk"))
	return strings.Join(lines, "\n")
}

// publicApprovalFormJSON renders the approval SELECT (values are raw ACP
// option ids) plus the optional feedback TEXT field.
func publicApprovalFormJSON(options []common.PermissionOption) string {
	opts := make([]map[string]string, 0, len(options))
	for _, o := range options {
		opts = append(opts, map[string]string{"value": o.OptionID, "text": optionDisplayName(o)})
	}
	return jsonFields([]map[string]any{
		{
			"name":     "approval",
			"type":     "SELECT",
			"required": true,
			"label":    common.T("PushApprovalChooseAction"),
			"options":  opts,
		},
		{
			"name":         "feedback",
			"type":         "TEXT",
			"required":     false,
			"label":        common.T("PushApprovalFeedbackLabel"),
			"placeholder":  common.T("PushApprovalFeedbackLabel"),
			"defaultValue": "",
		},
	})
}

// publicApprovalPendingParams renders the active approval card.
func publicApprovalPendingParams(heading string, req common.PermissionRequest, options []common.PermissionOption) map[string]string {
	desc := approvalDescriptions(req) + "\n\n" + common.T("PushAskCardCancelNotice")
	params := publicFormParams(approvalFormActionID, heading, desc,
		"pending", common.T("PushApprovalSubmitChoice"), publicApprovalFormJSON(options))
	params["lastMessage"] = common.T("PushApprovalTitle") + " · " + req.ToolName
	return params
}

// publicApprovalTerminalParams renders a resolved approval card. cardStatus is
// "submitted" (acted on) or "expired" (ended elsewhere / invalid).
func publicApprovalTerminalParams(heading string, req common.PermissionRequest, cardStatus, statusText, note string) map[string]string {
	desc := statusText + "\n\n" + approvalDescriptions(req)
	if note != "" {
		desc += "\n\n" + note
	}
	params := publicFormParams("readonly", heading, desc, cardStatus, statusText, publicEmptyFormJSON())
	params["lastMessage"] = statusText
	return params
}

// findApprovalOption maps a public-template SELECT value back to one known
// ACP option. Both the {index,value} callback shape and a bare option-id
// string are accepted.
func findApprovalOption(options []common.PermissionOption, raw any) (common.PermissionOption, bool) {
	value := ""
	switch v := raw.(type) {
	case string:
		value = v
	case map[string]any:
		value, _ = v["value"].(string)
	}
	if value == "" {
		return common.PermissionOption{}, false
	}
	for _, o := range options {
		if o.OptionID == value {
			return o, true
		}
	}
	return common.PermissionOption{}, false
}
