package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A stored legacy question card replays as the cb-card ask block, and a payload
// with no questions at all replays as nothing.
func TestCardAsTextRendersTheAskBlock(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []string
	}{
		{name: "invalid json", input: `{`, want: nil},
		{name: "no questions", input: `{"type":"ask-question"}`, want: nil},
		{name: "empty list", input: `{"questions":[]}`, want: nil},
		{
			name: "header and question", input: `{"questions":[{"header":"H","question":"Q"}]}`,
			want: []string{"```cb-card", `"card":"ask"`, `"header":"H"`, `"question":"Q"`},
		},
		{
			name: "two items", input: `{"questions":[{"header":"A","question":"one"},{"header":"B","question":"two"}]}`,
			want: []string{`"question":"one"`, `"question":"two"`},
		},
		{
			name: "options kept", input: `{"questions":[{"question":"Q","options":[{"label":"A","description":"d"},{"label":"B"}]}]}`,
			want: []string{`"label":"A"`, `"description":"d"`, `"label":"B"`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cardAsText([]byte(tc.input))
			if len(tc.want) == 0 {
				assert.Equal(t, "", got)
				return
			}
			for _, w := range tc.want {
				assert.Contains(t, got, w)
			}
		})
	}
}
