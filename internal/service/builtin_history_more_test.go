package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A stored card whose items carry no options cannot be expressed as an
// ask-question block (the parser only accepts a payload with a list), so it
// degrades to plain lines instead of emitting something the model could never
// legally produce.
func TestCardAsTextFallsBackToPlainLines(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "invalid json", input: `{`, want: ""},
		{name: "no questions", input: `{"type":"ask-question"}`, want: ""},
		{name: "empty list", input: `{"questions":[]}`, want: ""},
		{name: "header and question", input: `{"questions":[{"header":"H","question":"Q"}]}`, want: "H: Q"},
		// A header with no question text is not a question: normalization drops
		// it rather than inventing one.
		{name: "header only", input: `{"questions":[{"header":"H"}]}`, want: ""},
		{name: "question only", input: `{"questions":[{"question":"Q"}]}`, want: "Q"},
		{name: "question repeats header", input: `{"questions":[{"header":"H","question":"H"}]}`, want: "H"},
		{name: "two items", input: `{"questions":[{"header":"A","question":"one"},{"header":"B","question":"two"}]}`, want: "A: one\nB: two"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, cardAsText([]byte(tc.input)))
		})
	}
}

// Options make the card renderable, so it goes back to the block form the model
// is told to emit.
func TestCardAsTextRendersABlockWhenOptionsExist(t *testing.T) {
	got := cardAsText([]byte(`{"questions":[{"question":"Q","options":[{"label":"A"},{"label":"B"}]}]}`))
	assert.Contains(t, got, "<clawbench-ask-question")
	assert.Contains(t, got, "A")
}
