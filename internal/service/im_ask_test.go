package service

import (
	"testing"

	"clawbench/internal/model"
)

func TestAskQuestionsFromBlocks(t *testing.T) {
	blocks := []model.ContentBlock{
		{
			Type: "tool_use",
			Name: "AskUserQuestion",
			ID:   "ask-1",
			Input: map[string]any{
				"questions": []any{
					map[string]any{
						"header":   "方案",
						"question": "用哪个方案？",
						"options": []any{
							map[string]any{"label": "A", "description": "快"},
							map[string]any{"label": "B", "description": "稳"},
						},
					},
				},
			},
		},
	}
	cards := askQuestionsFromBlocks(blocks)
	if len(cards) != 1 {
		t.Fatalf("cards = %d, want 1", len(cards))
	}
	if cards[0].Question != "用哪个方案？" || len(cards[0].Options) != 2 {
		t.Fatalf("unexpected card: %+v", cards[0])
	}
	if cards[0].Options[1].Label != "B" || cards[0].Options[1].Description != "稳" {
		t.Fatalf("unexpected option: %+v", cards[0].Options[1])
	}
}

func TestAskQuestionsFromBlocks_SkipsSubAgentAndOtherTools(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "AskUserQuestion", ParentToolCallID: "call_parent", Input: map[string]any{
			"questions": []any{map[string]any{"question": "sub?", "options": []any{map[string]any{"label": "A"}}}},
		}},
		{Type: "tool_use", Name: "Bash", Input: map[string]any{"command": "ls"}},
	}
	if got := askQuestionsFromBlocks(blocks); len(got) != 0 {
		t.Fatalf("unexpected cards: %+v", got)
	}
}

func TestCreatedFilePaths(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "write", Done: true, FilePath: "/p/a.md"},
		{Type: "tool_use", Name: "Write", Done: true, Input: map[string]any{"file_path": "/p/b.md"}},
		{Type: "tool_use", Name: "write", Done: true, FilePath: "/p/a.md"},
		{Type: "tool_use", Name: "write", Done: true, Input: map[string]any{"file_path": "out/c.md"}},
		{Type: "tool_use", Name: "write", Done: false, FilePath: "/p/draft.md"},
		{Type: "tool_use", Name: "write", Done: true, Status: "interrupted", FilePath: "/p/stopped.md"},
		{Type: "tool_use", Name: "write", Done: true, ParentToolCallID: "call_sub", FilePath: "/p/sub.md"},
		{Type: "tool_use", Name: "edit", Done: true, FilePath: "/p/edited.md"},
	}
	got := createdFilePaths(blocks, "/proj")
	want := []string{"/p/a.md", "/p/b.md", "/proj/out/c.md"}
	if len(got) != len(want) {
		t.Fatalf("createdFilePaths = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("createdFilePaths = %v, want %v", got, want)
		}
	}
}
