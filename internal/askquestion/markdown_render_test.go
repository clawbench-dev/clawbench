package askquestion

import (
	"reflect"
	"strings"
	"testing"
)

// Markdown must produce the payload shape the system prompt documents, so the
// replayed card is a legal example for the model to imitate.
func TestMarkdown_MatchesTheDocumentedShape(t *testing.T) {
	got := Markdown([]Item{{
		Header:   "Approach",
		Question: "Which approach do you prefer?",
		Options: []Option{
			{Label: "Option A", Description: "Fast but less safe"},
			{Label: "Option B", Description: "Safe but slower"},
		},
	}})
	want := strings.Join([]string{
		"<clawbench-ask-question>",
		"**Approach**",
		"Which approach do you prefer?",
		"- Option A — Fast but less safe",
		"- Option B — Safe but slower",
		"</clawbench-ask-question>",
	}, "\n")
	if got != want {
		t.Fatalf("unexpected render:\n got: %q\nwant: %q", got, want)
	}
}

// A checkbox list is how multi-select is expressed; a plain list means single.
func TestMarkdown_MultiSelectUsesCheckboxes(t *testing.T) {
	got := Markdown([]Item{{
		Header:      "Enable",
		MultiSelect: true,
		Options:     []Option{{Label: "A"}, {Label: "B"}},
	}})
	if !strings.Contains(got, "- [ ] A") || !strings.Contains(got, "- [ ] B") {
		t.Fatalf("a multi-select card must use checkboxes, got %q", got)
	}
}

// The header may be the whole question (the prompt's checkbox example), and a
// question identical to the header must not be written twice.
func TestMarkdown_HeaderOnlyQuestion(t *testing.T) {
	got := Markdown([]Item{{
		Header:   "Which features?",
		Question: "Which features?",
		Options:  []Option{{Label: "A"}},
	}})
	if strings.Count(got, "Which features?") != 1 {
		t.Fatalf("the question must be written once, got %q", got)
	}
}

// The render is only useful if it parses back to the same card — otherwise the
// model is being shown a shape the parser rejects.
func TestMarkdown_RoundTripsThroughTheParser(t *testing.T) {
	cases := []Item{
		{
			Header:   "选哪个",
			Question: "两种都可以，你定。",
			Options: []Option{
				{Label: "甲", Description: "快"},
				{Label: "乙"},
			},
		},
		{
			Header:      "Which features?",
			MultiSelect: true,
			Options:     []Option{{Label: "Syntax highlighting", Description: "color-code tokens"}},
		},
		{
			Question: "只有一个问题，没有标题？",
			Options:  []Option{{Label: "是"}, {Label: "否"}},
		},
	}
	for _, want := range cases {
		got := ParseItems(innerOf(t, Markdown([]Item{want})))
		if len(got) != 1 {
			t.Fatalf("rendered card did not parse back: %+v -> %q", want, Markdown([]Item{want}))
		}
		if !reflect.DeepEqual(got[0], want) {
			t.Fatalf("round trip changed the card:\n got: %+v\nwant: %+v", got[0], want)
		}
	}
}

// Several questions are several tags, and the parser reads them all.
func TestMarkdown_OneTagPerQuestion(t *testing.T) {
	items := []Item{
		{Header: "第一个", Options: []Option{{Label: "甲"}}},
		{Header: "第二个", Options: []Option{{Label: "乙"}}},
	}
	text := Markdown(items)
	if strings.Count(text, "<clawbench-ask-question>") != 2 {
		t.Fatalf("expected one tag per question, got %q", text)
	}
	if got := AllItems(Extract(text)); !reflect.DeepEqual(got, items) {
		t.Fatalf("round trip changed the cards:\n got: %+v\nwant: %+v", got, items)
	}
}

// A card with no options cannot be expressed as a tag: the parser only accepts
// a payload that carries a list. The renderer still emits the block, so this
// test pins the contract callers must know — such a card comes back empty and
// the caller has to fall back to plain text.
func TestMarkdown_NoOptionsIsNotACard(t *testing.T) {
	text := Markdown([]Item{{Header: "只有标题"}})
	if got := ParseItems(innerOf(t, text)); got != nil {
		t.Fatalf("a card without options must not parse as one, got %+v", got)
	}
}

// innerOf returns the payload between the tag wrapper.
func innerOf(t *testing.T, block string) string {
	t.Helper()
	start := strings.Index(block, ">")
	end := strings.LastIndex(block, "</clawbench-ask-question>")
	if start < 0 || end < 0 || end <= start {
		t.Fatalf("not a tag block: %q", block)
	}
	return block[start+1 : end]
}
