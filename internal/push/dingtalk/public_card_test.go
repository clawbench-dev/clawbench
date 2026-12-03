package dingtalk

import (
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// One public card carries every question (q0..qN). Its description must make
// the count visible and add the multi-select hint as soon as ANY question is
// multi-select — not just the first one.
func TestPublicAskPendingParams_HintReflectsAllQuestions(t *testing.T) {
	multi := sampleAskQuestions() // q0 single, q1 multi
	params := publicAskPendingParams("ClawBench | demo", multi)
	desc := params["question_desc"]
	for _, want := range []string{
		common.T("PushAskCardCount", map[string]any{common.TemplateCount: 2}),
		common.T("PushAskMultiHint"),
		"1. 用哪个方案？", "2. 包含哪些？",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("multi-card desc missing %q:\n%s", want, desc)
		}
	}

	singleOnly := []model.AskQuestionCard{multi[0]}
	desc = publicAskPendingParams("h", singleOnly)["question_desc"]
	if strings.Contains(desc, common.T("PushAskMultiHint")) {
		t.Errorf("single-select card must not advertise a multi-select hint:\n%s", desc)
	}
	if strings.Contains(desc, common.T("PushAskCardCount", map[string]any{common.TemplateCount: 2})) {
		t.Errorf("single-question card must not claim two questions:\n%s", desc)
	}
}

// Every resolved card must leave a terminal chip and an empty form so a
// delayed tap cannot re-submit an answer. A pending card is not a resolved
// path and is checked separately in ask_test.go.
func TestPublicAskTerminalParams_LockChipOnEveryResolvedPath(t *testing.T) {
	questions := sampleAskQuestions()
	cases := map[string]map[string]string{
		"submitted": publicAskSubmittedParams(questions, "- A"),
		"resolved":  publicAskResolvedParams(),
		"changed":   publicAskChangedParams(),
	}
	for name, params := range cases {
		t.Run(name, func(t *testing.T) {
			if params["card_status"] != "submitted" && params["card_status"] != "expired" {
				t.Errorf("card_status = %q, want a terminal state", params["card_status"])
			}
			if params["question_id"] != "readonly" {
				t.Errorf("question_id = %q, want readonly", params["question_id"])
			}
			if params["form"] != publicEmptyFormJSON() {
				t.Errorf("form = %q, want an empty form", params["form"])
			}
			if params["form_btn_text"] == common.T("PushAskCardSubmitAll") {
				t.Error("a terminal card must not advertise the submit button")
			}
			if strings.TrimSpace(params["lastMessage"]) == "" {
				t.Error("terminal card must say why it is locked")
			}
		})
	}
}
