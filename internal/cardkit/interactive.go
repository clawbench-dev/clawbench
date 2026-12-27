//nolint:goconst // JSON response field names are domain strings, not config constants
package cardkit

import (
	"encoding/json"
	"fmt"
	"strings"
)

// The platform's interactive cards: their strict payload checkers and the
// answer validation shared by every producer of an answer (the HTTP handler
// and, later, the pending-card registry). The credential card (`secret`) has a
// payload but no answer batch — its answer is the vault write behind
// /api/secrets/request/respond, not a list of choices.

// Answer is one item of a card's answer batch.
//
// Selected carries the chosen option labels for an ask card and the chosen
// option ids for a confirm card. Custom is optional free text (ask only): on a
// question with options it is a supplementary remark beside the choice (or the
// answer itself when nothing is selected), and on a free-text question it is
// the answer. Empty Selected with no Custom means the user skipped that
// question — "continue without it, do not ask again, and do not treat the skip
// as permission".
type Answer struct {
	ID       string   `json:"id"`
	Selected []string `json:"selected"`
	Custom   string   `json:"custom,omitempty"`
}

// validateAskPayload is the ask card's strict payload checker.
//
// Shape: {"questions":[{"id"?, "header"?, "question", "multiSelect"?, "options"?:[{"label","description"?}]}]}
//
// Missing ids are filled in as q1..qN so the answer batch can always name its
// questions. Unknown keys are refused (the same strictness as attribute cards).
func validateAskPayload(data map[string]json.RawMessage) (map[string]any, string) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	for k := range data {
		if k != "questions" {
			return nil, ReasonBadAttribute
		}
	}
	rawQuestions, ok := data["questions"]
	if !ok || isBlank(rawQuestions) {
		return nil, ReasonMissingAttr
	}
	var list []json.RawMessage
	if err := json.Unmarshal(rawQuestions, &list); err != nil || list == nil || len(list) == 0 {
		return nil, ReasonBadAttribute
	}

	out := make([]any, 0, len(list))
	seen := make(map[string]bool, len(list))
	for i, rawQ := range list {
		var q map[string]json.RawMessage
		if err := json.Unmarshal(rawQ, &q); err != nil || q == nil {
			return nil, ReasonBadAttribute
		}
		for k := range q {
			switch k {
			case "id", "header", "question", "multiSelect", "options":
			default:
				return nil, ReasonBadAttribute
			}
		}
		id := fmt.Sprintf("q%d", i+1)
		if rawID, ok := q["id"]; ok {
			var s string
			if err := json.Unmarshal(rawID, &s); err != nil || strings.TrimSpace(s) == "" {
				return nil, ReasonBadAttribute
			}
			id = strings.TrimSpace(s)
		}
		if seen[id] {
			return nil, ReasonBadAttribute
		}
		seen[id] = true

		rawQuestion, ok := q["question"]
		if !ok || isBlank(rawQuestion) {
			return nil, ReasonMissingAttr
		}
		var question string
		if err := json.Unmarshal(rawQuestion, &question); err != nil {
			return nil, ReasonBadAttribute
		}
		question = strings.TrimSpace(question)
		if question == "" {
			return nil, ReasonMissingAttr
		}

		item := map[string]any{"id": id, "question": question, "multiSelect": false}
		if rawHeader, ok := q["header"]; ok && !isBlank(rawHeader) {
			var h string
			if err := json.Unmarshal(rawHeader, &h); err != nil {
				return nil, ReasonBadAttribute
			}
			if strings.TrimSpace(h) != "" {
				item["header"] = strings.TrimSpace(h)
			}
		}
		if rawMulti, ok := q["multiSelect"]; ok && !isBlank(rawMulti) {
			var b bool
			if err := json.Unmarshal(rawMulti, &b); err != nil {
				return nil, ReasonBadAttribute
			}
			item["multiSelect"] = b
		}
		if rawOptions, ok := q["options"]; ok && !isBlank(rawOptions) {
			var rawList []json.RawMessage
			if err := json.Unmarshal(rawOptions, &rawList); err != nil || len(rawList) == 0 {
				return nil, ReasonBadAttribute
			}
			options := make([]any, 0, len(rawList))
			labels := make(map[string]bool, len(rawList))
			for _, rawOpt := range rawList {
				var opt map[string]json.RawMessage
				if err := json.Unmarshal(rawOpt, &opt); err != nil || opt == nil {
					return nil, ReasonBadAttribute
				}
				for k := range opt {
					if k != "label" && k != "description" {
						return nil, ReasonBadAttribute
					}
				}
				rawLabel, ok := opt["label"]
				if !ok || isBlank(rawLabel) {
					return nil, ReasonMissingAttr
				}
				var label string
				if err := json.Unmarshal(rawLabel, &label); err != nil {
					return nil, ReasonBadAttribute
				}
				label = strings.TrimSpace(label)
				if label == "" {
					return nil, ReasonMissingAttr
				}
				if labels[label] {
					return nil, ReasonBadAttribute
				}
				labels[label] = true
				o := map[string]any{"label": label}
				if rawDesc, ok := opt["description"]; ok && !isBlank(rawDesc) {
					var d string
					if err := json.Unmarshal(rawDesc, &d); err != nil {
						return nil, ReasonBadAttribute
					}
					if strings.TrimSpace(d) != "" {
						o["description"] = strings.TrimSpace(d)
					}
				}
				options = append(options, o)
			}
			item["options"] = options
		}
		out = append(out, item)
	}
	return map[string]any{"questions": out}, ""
}

// confirmOptionKinds is the ACP permission option vocabulary. The kind is only
// used to color buttons; business logic reads the option id.
var confirmOptionKinds = map[string]bool{
	"allow_once":    true,
	"allow_always":  true,
	"reject_once":   true,
	"reject_always": true,
}

// validateConfirmPayload is the confirm card's strict payload checker.
//
// Shape: {"title": "...", "detail"?: "...", "options": [{"id","label","kind"?}]}
// A confirm card always asks one question with id "decision".
func validateConfirmPayload(data map[string]json.RawMessage) (map[string]any, string) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	for k := range data {
		if k != "title" && k != "detail" && k != "options" {
			return nil, ReasonBadAttribute
		}
	}
	rawTitle, ok := data["title"]
	if !ok || isBlank(rawTitle) {
		return nil, ReasonMissingAttr
	}
	var title string
	if err := json.Unmarshal(rawTitle, &title); err != nil {
		return nil, ReasonBadAttribute
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, ReasonMissingAttr
	}
	out := map[string]any{"title": title}
	if rawDetail, hasDetail := data["detail"]; hasDetail && !isBlank(rawDetail) {
		var d string
		if err := json.Unmarshal(rawDetail, &d); err != nil {
			return nil, ReasonBadAttribute
		}
		if strings.TrimSpace(d) != "" {
			out["detail"] = strings.TrimSpace(d)
		}
	}
	rawOptions, ok := data["options"]
	if !ok || isBlank(rawOptions) {
		return nil, ReasonMissingAttr
	}
	var list []json.RawMessage
	if err := json.Unmarshal(rawOptions, &list); err != nil || len(list) < 2 {
		return nil, ReasonBadAttribute
	}
	seen := make(map[string]bool, len(list))
	options := make([]any, 0, len(list))
	for _, rawOpt := range list {
		var opt map[string]json.RawMessage
		if err := json.Unmarshal(rawOpt, &opt); err != nil || opt == nil {
			return nil, ReasonBadAttribute
		}
		for k := range opt {
			if k != "id" && k != "label" && k != "kind" {
				return nil, ReasonBadAttribute
			}
		}
		rawID, ok := opt["id"]
		if !ok || isBlank(rawID) {
			return nil, ReasonMissingAttr
		}
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil {
			return nil, ReasonBadAttribute
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, ReasonMissingAttr
		}
		if seen[id] {
			return nil, ReasonBadAttribute
		}
		seen[id] = true
		rawLabel, ok := opt["label"]
		if !ok || isBlank(rawLabel) {
			return nil, ReasonMissingAttr
		}
		var label string
		if err := json.Unmarshal(rawLabel, &label); err != nil {
			return nil, ReasonBadAttribute
		}
		label = strings.TrimSpace(label)
		if label == "" {
			return nil, ReasonMissingAttr
		}
		o := map[string]any{"id": id, "label": label}
		if rawKind, ok := opt["kind"]; ok && !isBlank(rawKind) {
			var kind string
			if err := json.Unmarshal(rawKind, &kind); err != nil {
				return nil, ReasonBadAttribute
			}
			kind = strings.TrimSpace(kind)
			if !confirmOptionKinds[kind] {
				return nil, ReasonBadAttribute
			}
			o["kind"] = kind
		}
		options = append(options, o)
	}
	out["options"] = options
	return out, ""
}

// validateSecretPayload is the credential card's strict payload checker.
//
// Shape: {"name": "OPENAI_API_KEY", "description": "...", "reason": "..."} —
// the three fields secretrequest records when it asks for a missing credential
// (name and description become the vault entry, reason is what the user reads
// on the input card). Unknown keys are refused, like every other payload.
//
// name and reason are required exactly as the tool requires them
// (secrettools' requestTool refuses a call without them); description stays
// optional because a model is not asked for it and an empty value lands in the
// vault as an empty purpose, not as an error.
//
// The card is platform-authored, so a fence naming it is refused before its
// payload is read (ReasonPlatformOnly): this checker documents the shape and
// pins it in tests rather than guarding a real model-written block.
func validateSecretPayload(data map[string]json.RawMessage) (map[string]any, string) {
	for k := range data {
		if k != "name" && k != "description" && k != "reason" {
			return nil, ReasonBadAttribute
		}
	}
	out := make(map[string]any, 3)
	for _, field := range []string{"name", "description", "reason"} {
		raw, ok := data[field]
		if !ok {
			if field == "description" {
				out[field] = ""
				continue
			}
			return nil, ReasonMissingAttr
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, ReasonBadAttribute
		}
		v = strings.TrimSpace(v)
		if v == "" && field != "description" {
			return nil, ReasonMissingAttr
		}
		out[field] = v
	}
	return out, ""
}

// ValidateAnswers checks an answer batch against a card's validated payload
// (the Attrs of a parsed card block, or the data the platform planted).
//
// The returned batch is normalised: one item per question, in the card's own
// question order. It is the single answer-validation entry for every channel.
func ValidateAnswers(spec Spec, data map[string]any, answers []Answer) ([]Answer, error) {
	switch spec.Tag {
	case "ask":
		return validateAskAnswers(data, answers)
	case "confirm":
		return validateConfirmAnswers(data, answers)
	case TagHandoff:
		return validateHandoffAnswers(data, answers)
	}
	return nil, fmt.Errorf("card %q is not answerable", spec.Tag)
}

func validateAskAnswers(data map[string]any, answers []Answer) ([]Answer, error) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	questions := answerMapSlice(data["questions"])
	if len(questions) == 0 {
		return nil, fmt.Errorf("the card has no questions")
	}
	byID := make(map[string]Answer, len(answers))
	for _, a := range answers {
		if a.ID == "" {
			return nil, fmt.Errorf("an answer is missing its question id")
		}
		if _, dup := byID[a.ID]; dup {
			return nil, fmt.Errorf("question %q is answered twice", a.ID)
		}
		byID[a.ID] = a
	}
	if len(byID) != len(questions) {
		return nil, fmt.Errorf("the answer batch must name each of the %d questions exactly once", len(questions))
	}
	out := make([]Answer, 0, len(questions))
	for _, q := range questions {
		id, _ := q["id"].(string)
		a, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("question %q is unanswered", id)
		}
		delete(byID, id)

		multi, _ := q["multiSelect"].(bool)
		labels := make(map[string]bool)
		for _, o := range answerMapSlice(q["options"]) {
			if l, ok := o["label"].(string); ok {
				labels[l] = true
			}
		}
		sel := a.Selected
		custom := strings.TrimSpace(a.Custom)
		seenSel := make(map[string]bool, len(sel))
		for _, s := range sel {
			if seenSel[s] {
				return nil, fmt.Errorf("question %q selects %q twice", id, s)
			}
			seenSel[s] = true
			if len(labels) > 0 && !labels[s] {
				return nil, fmt.Errorf("question %q has no option %q", id, s)
			}
		}
		if len(labels) == 0 && len(sel) > 0 {
			return nil, fmt.Errorf("question %q offers no options", id)
		}
		if !multi && len(sel) > 1 {
			return nil, fmt.Errorf("question %q is single-select", id)
		}
		// A single-select answer may carry a note beside the choice: the note is
		// a supplementary remark ("补充：…" in the answer message), not a third
		// option. A blocking ACP form needs exactly this — its "<key>_custom"
		// companion field collects text typed next to a chosen option.
		out = append(out, Answer{ID: id, Selected: append([]string(nil), sel...), Custom: custom})
	}
	if len(byID) != 0 {
		return nil, fmt.Errorf("the answer batch names questions the card does not ask")
	}
	return out, nil
}

func validateConfirmAnswers(data map[string]any, answers []Answer) ([]Answer, error) {
	options := answerMapSlice(data["options"])
	if len(options) < 2 {
		return nil, fmt.Errorf("the confirm card has no options")
	}
	ids := make(map[string]bool, len(options))
	for _, o := range options {
		if id, ok := o["id"].(string); ok {
			ids[id] = true
		}
	}
	if len(answers) != 1 || answers[0].ID != "decision" {
		return nil, fmt.Errorf("a confirm card takes exactly one answer with id \"decision\"")
	}
	if strings.TrimSpace(answers[0].Custom) != "" {
		return nil, fmt.Errorf("a confirm card does not take free text")
	}
	if len(answers[0].Selected) != 1 {
		return nil, fmt.Errorf("a confirm card takes exactly one option")
	}
	id := answers[0].Selected[0]
	if !ids[id] {
		return nil, fmt.Errorf("the confirm card has no option %q", id)
	}
	return []Answer{{ID: "decision", Selected: []string{id}}}, nil
}

// answerMapSlice reads a JSON array of objects (the shape a validated payload
// has after a JSON round-trip) as maps.
func answerMapSlice(v any) []map[string]any {
	switch list := v.(type) {
	case []map[string]any:
		return list
	case []any:
		out := make([]map[string]any, 0, len(list))
		for _, it := range list {
			m, ok := it.(map[string]any)
			if !ok {
				return nil
			}
			out = append(out, m)
		}
		return out
	}
	return nil
}

// validateHandoffPayload is the handoff card's strict payload checker.
//
// Shape: {"handoff": "<markdown>", "routes"?: ["edge-id", ...]}
//
// handoff is required (what the next step receives); routes is optional and may
// list several conditional edge ids (a step can match more than one branch).
// Unknown keys are refused, like every other payload.
func validateHandoffPayload(data map[string]json.RawMessage) (map[string]any, string) { //nolint:gocyclo // 逐字段严格校验，每步都要带上具体的拒绝原因
	for k := range data {
		if k != "handoff" && k != "routes" {
			return nil, ReasonBadAttribute
		}
	}
	rawHandoff, ok := data["handoff"]
	if !ok || isBlank(rawHandoff) {
		return nil, ReasonMissingAttr
	}
	var handoff string
	if err := json.Unmarshal(rawHandoff, &handoff); err != nil {
		return nil, ReasonBadAttribute
	}
	handoff = strings.TrimSpace(handoff)
	if handoff == "" {
		return nil, ReasonMissingAttr
	}
	out := map[string]any{"handoff": handoff}
	if rawRoutes, hasRoutes := data["routes"]; hasRoutes && !isBlank(rawRoutes) {
		var list []json.RawMessage
		if err := json.Unmarshal(rawRoutes, &list); err != nil {
			return nil, ReasonBadAttribute
		}
		routes := make([]any, 0, len(list))
		seen := make(map[string]bool, len(list))
		for _, rawRoute := range list {
			var r string
			if err := json.Unmarshal(rawRoute, &r); err != nil {
				return nil, ReasonBadAttribute
			}
			r = strings.TrimSpace(r)
			if r == "" || seen[r] {
				continue
			}
			seen[r] = true
			routes = append(routes, r)
		}
		if len(routes) > 0 {
			out["routes"] = routes
		}
	}
	return out, ""
}

// validateHandoffAnswers checks a handoff card's answer: it has exactly one
// question id "submit" and the only accepted choice is "submit" (the single
// 「提交到下一步」 button). No free text is taken.
func validateHandoffAnswers(_ map[string]any, answers []Answer) ([]Answer, error) {
	if len(answers) != 1 || answers[0].ID != "submit" {
		return nil, fmt.Errorf("a handoff card takes exactly one answer with id \"submit\"")
	}
	if strings.TrimSpace(answers[0].Custom) != "" {
		return nil, fmt.Errorf("a handoff card does not take free text")
	}
	if len(answers[0].Selected) != 1 || answers[0].Selected[0] != "submit" {
		return nil, fmt.Errorf("a handoff card's answer must be [\"submit\"]")
	}
	return []Answer{{ID: "submit", Selected: []string{"submit"}}}, nil
}
