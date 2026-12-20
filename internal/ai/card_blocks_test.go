package ai

import (
	"bytes"
	"log/slog"
	"strings"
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
		Prompt:      "emit the card block",
		PromptScope: "command:cb-task",
	}
}

// cardFence wraps a JSON payload in the fence the model writes.
func cardFence(payload string) string {
	return "```cb-card\n" + payload + "\n```"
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
	blocks := []model.ContentBlock{{Type: "text", Text: "建好了。\n" + cardFence(`{"card":"scheduled-task","data":{"id":42}}`) + "\n之后会按时跑。"}}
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
	got := ConvertCardBlocks([]model.ContentBlock{{Type: "text", Text: " " + cardFence(`{"card":"scheduled-task","data":{"id":7}}`) + " "}}, "card-1")
	if len(got) != 1 || got[0].Type != "card" {
		t.Fatalf("got %+v", got)
	}
}

func TestConvertCardBlocksKeepsUnparsedTag(t *testing.T) {
	withCardSpecs(t)
	in := []model.ContentBlock{{Type: "text", Text: "前\n" + cardFence(`{"card":"scheduled-task","data":{}}`) + "\n后"}}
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
	in := []model.ContentBlock{{Type: "text", Text: "````markdown\n```cb-card\n{\"card\":\"scheduled-task\",\"data\":{\"id\":1}}\n```\n````"}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("a card fence shown inside another fence became a card: %+v", got)
	}
}

// An undeclared card tag stays text. There is no empty-registry case any more:
// the platform's own cards are always registered.
func TestConvertCardBlocksWithoutRegistryIsNoop(t *testing.T) {
	cardkit.ResetForTest()
	t.Cleanup(cardkit.ResetForTest)
	in := []model.ContentBlock{{Type: "text", Text: cardFence(`{"card":"not-declared","data":{"id":1}}`)}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("got %+v", got)
	}
}

func TestConvertCardBlocksDoesNotMutateInput(t *testing.T) {
	withCardSpecs(t)
	text := "a\n" + cardFence(`{"card":"scheduled-task","data":{"id":1}}`) + "\nb"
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
		Text: cardFence(`{"card":"scheduled-task","data":{"id":1}}`) +
			"\n和\n" +
			cardFence(`{"card":"scheduled-task","data":{"id":2}}`),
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
		Text:             cardFence(`{"card":"scheduled-task","data":{"id":1}}`),
		ParentToolCallID: "agent-1",
	}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" {
		t.Fatalf("a sub-agent card block became a card: %+v", got)
	}
}

// The old tag form is not a card any more: it stays in the text as prose.
func TestConvertCardBlocksIgnoresOldTagForm(t *testing.T) {
	withCardSpecs(t)
	in := []model.ContentBlock{{Type: "text", Text: `建好了。 <scheduled-task id="42" /> 之后会按时跑。`}}
	got := ConvertCardBlocks(in, "card-1")
	if len(got) != 1 || got[0].Type != "text" || got[0].Text != in[0].Text {
		t.Fatalf("an old tag became a card: %+v", got)
	}
}

// A refused card block stays in the text as-is (the reader just sees a code
// block), and the rejection is reported through the log with the tag and the
// reason — otherwise a wrong card prompt or manifest has no visible cause
// anywhere: the reader sees valid-looking JSON that "did nothing".
func TestConvertCardBlocksLogsRejectedBlock(t *testing.T) {
	withCardSpecs(t)
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	text := "xx\n" + cardFence(`{"card":"scheduled-task","data":{"id":"42"}}`) + "\nyy"
	got := ConvertCardBlocks([]model.ContentBlock{{Type: "text", Text: text}}, "card-1")
	if len(got) != 1 || got[0].Type != "text" || got[0].Text != text {
		t.Fatalf("a refused block must stay in the text untouched: %+v", got)
	}
	logged := buf.String()
	if !strings.Contains(logged, "card block rejected") {
		t.Fatalf("rejection must be logged, got %q", logged)
	}
	if !strings.Contains(logged, "tag=scheduled-task") || !strings.Contains(logged, "reason=bad_attribute") {
		t.Fatalf("the log line must carry tag and reason, got %q", logged)
	}
}

// A block that parses is NOT logged as rejected.
func TestConvertCardBlocksDoesNotLogParsedBlock(t *testing.T) {
	withCardSpecs(t)
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	ConvertCardBlocks([]model.ContentBlock{{Type: "text", Text: cardFence(`{"card":"scheduled-task","data":{"id":1}}`)}}, "card-1")
	if strings.Contains(buf.String(), "card block rejected") {
		t.Fatalf("a valid block must not be logged as rejected: %q", buf.String())
	}
}
