package cardtext

import (
	"strings"
	"testing"

	"clawbench/internal/model"
)

func askQuestionBlock(questions ...map[string]any) model.ContentBlock {
	raw := make([]any, 0, len(questions))
	for _, q := range questions {
		raw = append(raw, q)
	}
	return model.ContentBlock{
		Type:  "card",
		ID:    "card-1-1",
		Name:  "ask",
		Input: map[string]any{"questions": raw},
		Text:  "等待你的回答",
		Done:  true,
	}
}

func TestAskQuestionsReadsCardBlocks(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "前言"},
		askQuestionBlock(map[string]any{
			"id": "q1", "header": "方案", "question": "选哪个？", "multiSelect": true,
			"options": []any{
				map[string]any{"label": "A", "description": "快"},
				map[string]any{"label": "B"},
			},
		}),
		// A different card type carries no questions.
		{Type: "card", ID: "card-1-2", Name: "scheduled-task", Input: map[string]any{"id": 1}},
		// A sub-agent's card is skipped.
		{
			Type: "card", ID: "card-1-3", Name: "ask", ParentToolCallID: "call-1",
			Input: map[string]any{"questions": []any{map[string]any{"question": "sub?"}}},
		},
	}
	qs := AskQuestions(blocks)
	if len(qs) != 1 {
		t.Fatalf("questions = %+v, want 1", qs)
	}
	q := qs[0]
	if q.ID != "q1" || q.Header != "方案" || q.Question != "选哪个？" || !q.MultiSelect {
		t.Fatalf("question = %+v", q)
	}
	if len(q.Options) != 2 || q.Options[0].Label != "A" || q.Options[0].Description != "快" || q.Options[1].Description != "" {
		t.Fatalf("options = %+v", q.Options)
	}
}

func TestPlainText(t *testing.T) {
	qs := []Question{
		{Question: "Which?", Header: "H", Options: []Option{{Label: "A", Description: "fast"}, {Label: "B"}}},
		{Header: "OnlyHeader", Options: []Option{{Label: "Yes"}}},
		{Question: "Free text?"},
	}
	got := PlainText(qs)
	want := "Which? (H): A — fast, B OnlyHeader: Yes Free text?"
	if got != want {
		t.Fatalf("PlainText = %q, want %q", got, want)
	}
}

func TestFenceBlockRoundTrips(t *testing.T) {
	qs := []Question{{
		ID: "q1", Header: "方案", Question: "选哪个？", MultiSelect: true,
		Options: []Option{{Label: "A", Description: "快"}, {Label: "B"}},
	}}
	fence := FenceBlock(qs)
	if !strings.HasPrefix(fence, "```cb-card\n") || !strings.HasSuffix(fence, "\n```") {
		t.Fatalf("fence = %q", fence)
	}
	if !strings.Contains(fence, `"card":"ask"`) || !strings.Contains(fence, `"multiSelect":true`) {
		t.Fatalf("fence = %q", fence)
	}
	if FenceBlock(nil) != "" {
		t.Fatal("no questions must render nothing")
	}
}

// withChinese pins the server language so the wording assertions below read the
// zh strings (the default localizer falls back to English).
func withChinese(t *testing.T) {
	t.Helper()
	prev := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prev })
}

func TestAnswerMessageMatchesOldSubmitWording(t *testing.T) {
	withChinese(t)
	qs := []Question{
		{ID: "q1", Header: "方案", Question: "你选哪种？", Options: []Option{{Label: "A"}, {Label: "B"}}},
		{ID: "q2", Question: "还要什么？"},
		{ID: "q3", Question: "被跳过的一题"},
	}
	answers := []model.CardAnswer{
		{ID: "q1", Selected: []string{"A"}},
		{ID: "q2", Custom: "加个日志"},
		{ID: "q3"}, // skipped
	}
	got := AnswerMessage(qs, answers)

	// Two answered questions: the skipped one is omitted and does not advance
	// the numbering. The note-only question uses the "答：" prefix (it IS the
	// answer), a note beside a selection uses "补充：".
	if !strings.Contains(got, "**1. 你选哪种？**") {
		t.Fatalf("first heading missing: %q", got)
	}
	if !strings.Contains(got, "**2. 还要什么？**") {
		t.Fatalf("second heading missing (or numbering wrong): %q", got)
	}
	if strings.Contains(got, "被跳过") {
		t.Fatalf("a skipped question must be left out: %q", got)
	}
	if !strings.Contains(got, "\n\n") || !strings.Contains(got, `答：`) {
		t.Fatalf("blocks must be double-newline separated: %q", got)
	}
}

func TestAnswerMessageNoteWithSelection(t *testing.T) {
	withChinese(t)
	qs := []Question{{ID: "q1", Question: "选哪个？"}}
	got := AnswerMessage(qs, []model.CardAnswer{{ID: "q1", Selected: []string{"A", "B"}, Custom: "再快一点"}})
	if !strings.Contains(got, "答：A、B") {
		t.Fatalf("selection line missing: %q", got)
	}
	if !strings.Contains(got, "补充：再快一点") {
		t.Fatalf("supplementary line missing: %q", got)
	}
}

func TestAnswerMessageEmptyWhenNothingAnswered(t *testing.T) {
	qs := []Question{{ID: "q1", Question: "Q"}}
	if got := AnswerMessage(qs, []model.CardAnswer{{ID: "q1"}}); got != "" {
		t.Fatalf("all-skipped must render nothing, got %q", got)
	}
}
