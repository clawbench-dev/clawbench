package ai

import (
	"testing"

	"clawbench/internal/cardkit"
	"clawbench/internal/model"
)

func cardTestSpec() cardkit.Spec {
	return cardkit.Spec{
		Tag:         "scheduled-task",
		App:         "task-card",
		Title:       "定时任务",
		Fallback:    "已创建定时任务 #{{id}}",
		Attributes:  []cardkit.Attr{{Name: "id", Required: true, Type: cardkit.AttrNumber}},
		Prompt:      "emit the tag",
		PromptScope: "command:cb-task",
	}
}

func withCardSpecs(t *testing.T) {
	t.Helper()
	if err := cardkit.Set([]cardkit.Spec{cardTestSpec()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cardkit.ResetForTest)
}

func TestConvertCardBlocksSplitsAroundTag(t *testing.T) {
	withCardSpecs(t)
	blocks := []model.ContentBlock{{Type: "text", Text: `建好了。 <scheduled-task id="42" /> 之后会按时跑。`}}
	got := ConvertCardBlocks(blocks, "card-1")

	if len(got) != 3 {
		t.Fatalf("got %d blocks, want 3: %+v", len(got), got)
	}
	if got[0].Type != "text" || got[0].Text != "建好了。" {
		t.Fatalf("block 0 = %+v", got[0])
	}
	if got[1].Type != "card" || got[1].Name != "scheduled-task" {
		t.Fatalf("block 1 = %+v", got[1])
	}
	if got[1].Input["id"] != int64(42) {
		t.Fatalf("card id = %#v", got[1].Input["id"])
	}
	if got[1].Text != "已创建定时任务 #42" {
		t.Fatalf("card fallback = %q", got[1].Text)
	}
	if got[1].ID != "card-1-1" {
		t.Fatalf("card id = %q, want card-1-1", got[1].ID)
	}
	if got[2].Type != "text" || got[2].Text != "之后会按时跑。" {
		t.Fatalf("block 2 = %+v", got[2])
	}
}

func TestConvertCardBlocksTagOnly(t *testing.T) {
	withCardSpecs(t)
	got := ConvertCardBlocks([]model.ContentBlock{{Type: "text", Text: ` <scheduled-task id="7" /> `}}, "card-1")
	if len(got) != 1 || got[0].Type != "card" {
		t.Fatalf("got %+v", got)
	}
}

func TestConvertCardBlocksKeepsUnparsedTag(t *testing.T) {
	withCardSpecs(t)
	in := []model.ContentBlock{{Type: "text", Text: `前 <scheduled-task /> 后`}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Text != in[0].Text {
		t.Fatalf("unparsed text changed: %q", got[0].Text)
	}
}

func TestConvertCardBlocksIgnoresFence(t *testing.T) {
	withCardSpecs(t)
	in := []model.ContentBlock{{Type: "text", Text: "```\n<scheduled-task id=\"1\" />\n```"}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("a fenced example became a card: %+v", got)
	}
}

func TestConvertCardBlocksWithoutRegistryIsNoop(t *testing.T) {
	cardkit.ResetForTest()
	in := []model.ContentBlock{{Type: "text", Text: `<scheduled-task id="1" />`}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("got %+v", got)
	}
}

func TestConvertCardBlocksDoesNotMutateInput(t *testing.T) {
	withCardSpecs(t)
	text := `a <scheduled-task id="1" /> b`
	in := []model.ContentBlock{{Type: "text", Text: text}}
	_ = ConvertCardBlocks(in, "card-1")
	if in[0].Text != text {
		t.Fatalf("input block was mutated: %q", in[0].Text)
	}
}

func TestConvertCardBlocksHandlesTwoTags(t *testing.T) {
	withCardSpecs(t)
	got := ConvertCardBlocks([]model.ContentBlock{{
		Type: "text",
		Text: `<scheduled-task id="1" /> 和 <scheduled-task id="2" />`,
	}}, "card-1")
	if len(got) != 3 {
		t.Fatalf("got %d blocks, want card/text/card: %+v", len(got), got)
	}
	if got[0].Type != "card" || got[1].Type != "text" || got[2].Type != "card" {
		t.Fatalf("types = %s/%s/%s", got[0].Type, got[1].Type, got[2].Type)
	}
}

func TestConvertCardBlocksSkipsSubagentContent(t *testing.T) {
	withCardSpecs(t)
	in := []model.ContentBlock{{
		Type:             "text",
		Text:             `<scheduled-task id="1" />`,
		ParentToolCallID: "agent-1",
	}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("a sub-agent tag became a card: %+v", got)
	}
}
