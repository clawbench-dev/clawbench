package common

import (
	"strings"
	"testing"

	"clawbench/internal/model"
)

// askBlock is a platform ask card block carrying one question.
func askBlock(question string, options ...string) model.ContentBlock {
	opts := make([]any, 0, len(options))
	for _, o := range options {
		opts = append(opts, map[string]any{"label": o})
	}
	q := map[string]any{"id": "q1", "question": question, "options": opts}
	return model.ContentBlock{
		Type:  "card",
		ID:    "card-1-1",
		Name:  "ask",
		Input: map[string]any{"questions": []any{q}},
		Text:  "等待你的回答",
	}
}

// The card must survive as readable text: the ask card block renders as the
// question plus its options.
func TestAskQuestionMarkdown_CardForm(t *testing.T) {
	blocks := []model.ContentBlock{askBlock("Which approach?", "Option A", "Option B")}

	got := AskQuestionMarkdown(blocks)

	if !strings.Contains(got, "Which approach?") {
		t.Fatalf("question text missing: %q", got)
	}
	if !strings.Contains(got, "Option A") || !strings.Contains(got, "Option B") {
		t.Fatalf("options missing: %q", got)
	}
	if strings.Contains(got, "cb-card") {
		t.Fatalf("raw block leaked into the chat text: %q", got)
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
	b := askBlock("sub?", "a")
	b.ParentToolCallID = "call-1"
	if got := AskQuestionMarkdown([]model.ContentBlock{b}); got != "" {
		t.Fatalf("sub-agent card must be skipped, got %q", got)
	}
}

// WeChat renders no Markdown, so the same card must arrive without markers.
func TestAskQuestionText_HasNoMarkup(t *testing.T) {
	blocks := []model.ContentBlock{askBlock("Which approach?", "Option A")}

	got := AskQuestionText(blocks)

	if strings.Contains(got, "**") {
		t.Fatalf("markup leaked into the WeChat body: %q", got)
	}
	if !strings.Contains(got, "Which approach?") || !strings.Contains(got, "Option A") {
		t.Fatalf("question/options missing: %q", got)
	}
}

// The spoken form is a flowing sentence, not a list.
func TestAskQuestionSpoken_FlowingSentence(t *testing.T) {
	blocks := []model.ContentBlock{askBlock("Which approach?", "Option A", "Option B")}
	got := AskQuestionSpoken(blocks)
	if !strings.Contains(got, "Which approach?: Option A, Option B") {
		t.Fatalf("spoken = %q", got)
	}
}
