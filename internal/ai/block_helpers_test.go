package ai

import (
	"testing"

	"clawbench/internal/model"
)

// --- StringsContainsAnyBlock ---

func TestStringsContainsAnyBlock_Found(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "hmm"},
		{Type: "text", Text: "before <clawbench-ask-question> after"},
	}
	if !StringsContainsAnyBlock(blocks, "<clawbench-ask-question") {
		t.Fatal("expected to find <clawbench-ask-question in text block")
	}
}

func TestStringsContainsAnyBlock_NotFound(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "plain text"},
	}
	if StringsContainsAnyBlock(blocks, "<clawbench-ask-question") {
		t.Fatal("expected not to find <clawbench-ask-question")
	}
}

func TestStringsContainsAnyBlock_Empty(t *testing.T) {
	if StringsContainsAnyBlock(nil, "<clawbench-ask-question") {
		t.Fatal("expected false for nil blocks")
	}
}

// --- RemoveRejectedToolBlocks ---

func TestRemoveRejectedToolBlocks_NoRejected(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "hello"},
		{Type: "tool_use", Name: "Read", ID: "1", Status: "success"},
	}
	result := RemoveRejectedToolBlocks(blocks)
	if len(result) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(result))
	}
}

func TestRemoveRejectedToolBlocks_RemovesRejectedTool(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "hello"},
		{Type: "tool_use", Name: "BadTool", ID: "2", Status: "error", Output: "not found in agent cli"},
		{Type: "warning", Text: "Tool BadTool not found in agent cli"},
	}
	result := RemoveRejectedToolBlocks(blocks)
	if len(result) != 1 {
		t.Fatalf("expected 1 block (text only), got %d: %+v", len(result), result)
	}
	if result[0].Type != "text" {
		t.Fatalf("expected text block, got %q", result[0].Type)
	}
}

func TestRemoveRejectedToolBlocks_KeepsNonRejectedErrors(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "GoodTool", ID: "3", Status: "error", Output: "permission denied"},
	}
	result := RemoveRejectedToolBlocks(blocks)
	if len(result) != 1 {
		t.Fatalf("expected 1 block, got %d", len(result))
	}
}

// TestRemoveRejectedToolBlocks_RemovesByFlagWithoutReadingOutput pins the main
// path of the fix: a backend that KNOWS the tool was missing flags the call, and
// the block is dropped even though its message says nothing about a CLI. The
// 78321 duplicate card came from exactly this — the builtin backend's
// `There is no tool named "AskUserQuestion".` matched no text marker, so the
// failed call rendered next to the real card.
func TestRemoveRejectedToolBlocks_RemovesByFlagWithoutReadingOutput(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "问题在下面"},
		{
			Type: "tool_use", Name: "AskUserQuestion", ID: "2", Status: "error",
			Output:          `There is no tool named "AskUserQuestion". Available tools: read, bash.`,
			NotFoundThisRun: true,
		},
		{Type: "tool_use", Name: "AskUserQuestion", ID: "3", Status: "success"},
	}
	result := RemoveRejectedToolBlocks(blocks)
	if len(result) != 2 {
		t.Fatalf("expected the failed call to be dropped and the real card kept, got %+v", result)
	}
	if result[1].Type != "tool_use" || result[1].ID != "3" {
		t.Fatalf("the successful card must survive, got %+v", result[1])
	}
}

// TestRemoveRejectedToolBlocks_ErrorTextWithoutFlagIsNotEnough pins the other
// side: an ordinary failure whose text merely mentions a missing name must NOT
// be deleted, or the transcript would lose real tool calls.
func TestRemoveRejectedToolBlocks_ErrorTextWithoutFlagIsNotEnough(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "bash", ID: "4", Status: "error", Output: "cat: no such file or directory"},
	}
	result := RemoveRejectedToolBlocks(blocks)
	if len(result) != 1 {
		t.Fatalf("a genuine failure must be kept, got %+v", result)
	}
}

// --- ConvertCardBlocks: answerable cards ---

// An ask card is a declared cb-card; the converted block carries the channel its
// declaration names so the client knows an answer becomes a user message.
func TestConvertCardBlocks_AskCardCarriesChannel(t *testing.T) {
	blocks := []model.ContentBlock{{
		Type: "text",
		Text: "先问一句：\n```cb-card\n{\"card\":\"ask\",\"data\":{\"questions\":[{\"id\":\"q1\",\"question\":\"选哪个？\",\"options\":[{\"label\":\"A\"},{\"label\":\"B\"}]}]}}\n```\n问完了。",
	}}
	result := ConvertCardBlocks(blocks, "card-9")
	var card *model.ContentBlock
	for i := range result {
		if result[i].Type == "card" {
			card = &result[i]
		}
	}
	if card == nil {
		t.Fatalf("no card block converted: %+v", result)
	}
	if card.Name != "ask" || card.CardChannel != "message" || card.Text != "等待你的回答" {
		t.Fatalf("card = %+v", *card)
	}
	if card.CardState != "" {
		t.Fatalf("an inline model card must not carry a state, got %q", card.CardState)
	}
	qs, _ := card.Input["questions"].([]any)
	if len(qs) != 1 {
		t.Fatalf("questions = %+v", card.Input)
	}
}
