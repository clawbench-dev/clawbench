package service

import (
	"encoding/json"
	"testing"

	"clawbench/internal/cardkit"
	"clawbench/internal/model"
)

func withLegacyCardSpec(t *testing.T) {
	t.Helper()
	err := cardkit.Set([]cardkit.Spec{{
		Tag:         "scheduled-task",
		App:         "task-card",
		Title:       "任务",
		Fallback:    "已创建 #{{id}}",
		Attributes:  []cardkit.Attr{{Name: "id", Required: true, Type: cardkit.AttrNumber}},
		Prompt:      "emit it",
		PromptScope: "always",
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cardkit.ResetForTest)
}

func TestConvertLegacyCardContent(t *testing.T) {
	withLegacyCardSpec(t)
	content := `{"blocks":[{"type":"text","text":"建好了 <scheduled-task id=\"42\" />"}]}`

	got := convertLegacyCardContent(content, 7)
	var payload struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(got), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Blocks) != 2 {
		t.Fatalf("blocks = %+v", payload.Blocks)
	}
	if payload.Blocks[1].Type != "card" || payload.Blocks[1].ID != "card-7-1" {
		t.Fatalf("card block = %+v", payload.Blocks[1])
	}
}

func TestConvertLegacyCardContentLeavesOtherRowsAlone(t *testing.T) {
	withLegacyCardSpec(t)
	for _, content := range []string{
		`{"blocks":[{"type":"text","text":"no card here"}]}`,
		`not json`,
		`{"metadata":{}}`,
	} {
		if got := convertLegacyCardContent(content, 1); got != content {
			t.Fatalf("content changed: %q -> %q", content, got)
		}
	}
}
