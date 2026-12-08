package common

import (
	"strings"
	"testing"

	"clawbench/internal/askquestion"
	"clawbench/internal/model"
)

// The card must survive as readable text: probe=tag parses the
// <clawbench-ask-question> form into items before rendering.
func TestAskQuestionMarkdown_TagForm(t *testing.T) {
	blocks := []model.ContentBlock{{
		Type: "text",
		Text: "<clawbench-ask-question>\n**Approach**\nWhich approach?\n- Option A — fast\n- Option B\n</clawbench-ask-question>",
	}}

	got := AskQuestionMarkdown(blocks)

	if !strings.Contains(got, "Which approach?") {
		t.Fatalf("question text missing: %q", got)
	}
	if !strings.Contains(got, "Option A — fast") {
		t.Fatalf("option with description missing: %q", got)
	}
	if !strings.Contains(got, "Option B") {
		t.Fatalf("option without description missing: %q", got)
	}
	if strings.Contains(got, "clawbench-ask-question") {
		t.Fatalf("raw tag leaked into the chat text: %q", got)
	}
}

// probe=tool_use normalizes options before rendering.
func TestAskQuestionMarkdown_ToolUseForm(t *testing.T) {
	blocks := []model.ContentBlock{{
		Type: "tool_use",
		Name: "AskUserQuestion",
		Input: map[string]any{
			askquestion.KeyQuestions: []any{
				map[string]any{
					"question": "Ship it?",
					"options":  []any{"Yes", "No"},
				},
			},
		},
	}}

	got := AskQuestionMarkdown(blocks)

	if !strings.Contains(got, "Ship it?") || !strings.Contains(got, "Yes") || !strings.Contains(got, "No") {
		t.Fatalf("question/options missing: %q", got)
	}
}

// A message with no card must render nothing, so the caller keeps the ordinary
// reply preview instead of replacing it with an empty body.
func TestAskQuestionMarkdown_NoCard(t *testing.T) {
	blocks := []model.ContentBlock{{Type: "text", Text: "just an answer"}}
	if got := AskQuestionMarkdown(blocks); got != "" {
		t.Fatalf("expected empty for a card-less reply, got %q", got)
	}
}

// A sub-agent's card is not the main agent's question.
func TestAskQuestionMarkdown_SkipsSubAgent(t *testing.T) {
	blocks := []model.ContentBlock{{
		Type:             "tool_use",
		Name:             "AskUserQuestion",
		ParentToolCallID: "call-1",
		Input: map[string]any{
			askquestion.KeyQuestions: []any{map[string]any{"question": "sub?", "options": []any{"a"}}},
		},
	}}
	if got := AskQuestionMarkdown(blocks); got != "" {
		t.Fatalf("sub-agent card must be skipped, got %q", got)
	}
}

// WeChat renders no Markdown, so the same card must arrive without markers.
func TestAskQuestionText_HasNoMarkup(t *testing.T) {
	blocks := []model.ContentBlock{{
		Type: "text",
		Text: "<clawbench-ask-question>\n**Approach**\nWhich approach?\n- Option A\n</clawbench-ask-question>",
	}}

	got := AskQuestionText(blocks)

	if strings.Contains(got, "**") {
		t.Fatalf("markup leaked into the WeChat body: %q", got)
	}
	if !strings.Contains(got, "Which approach?") || !strings.Contains(got, "Option A") {
		t.Fatalf("question/options missing: %q", got)
	}
}
