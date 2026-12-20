package model

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestContentBlockMarshalsFullAndSlimBlocksIsExplicit(t *testing.T) {
	// A ContentBlock marshals itself in FULL — nothing is dropped behind the
	// caller's back (an implicit slimming MarshalJSON used to strip input/output
	// from every marshal, including the final_blocks frame that promises the
	// finished turn). The stored shape is explicit: model.SlimBlocks.
	block := ContentBlock{
		Type:     "tool_use",
		Name:     "Read",
		ID:       "t1",
		Input:    map[string]any{"file_path": "/a.go", "content": "very long content..."},
		Output:   "file contents here",
		Status:   "success",
		Done:     true,
		Summary:  "a.go",
		FilePath: "/a.go",
	}

	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	// Full serialization keeps everything.
	if parsed["type"] != "tool_use" {
		t.Errorf("expected type=tool_use, got %v", parsed["type"])
	}
	if parsed["name"] != "Read" {
		t.Errorf("expected name=Read, got %v", parsed["name"])
	}
	if parsed["id"] != "t1" {
		t.Errorf("expected id=t1, got %v", parsed["id"])
	}
	if parsed["summary"] != "a.go" {
		t.Errorf("expected summary=a.go, got %v", parsed["summary"])
	}
	if _, ok := parsed["input"]; !ok {
		t.Error("a full marshal must carry input")
	}
	if parsed["output"] != "file contents here" {
		t.Errorf("a full marshal must carry output, got %v", parsed["output"])
	}

	// The slim shape is opt-in, and drops exactly input/output.
	slimData, err := json.Marshal(SlimBlocks([]ContentBlock{block}))
	if err != nil {
		t.Fatalf("slim marshal failed: %v", err)
	}
	var slimList []map[string]any
	if err := json.Unmarshal(slimData, &slimList); err != nil {
		t.Fatalf("slim unmarshal failed: %v", err)
	}
	if len(slimList) != 1 {
		t.Fatalf("slim list length = %d, want 1", len(slimList))
	}
	slim := slimList[0]
	if _, ok := slim["input"]; ok {
		t.Error("input should not be present in the slim shape")
	}
	if _, ok := slim["output"]; ok {
		t.Error("output should not be present in the slim shape")
	}
	for _, key := range []string{"type", "name", "id", "status", "done", "summary", "file_path"} {
		if _, ok := slim[key]; !ok {
			t.Errorf("slim shape lost %q: %v", key, slim)
		}
	}
}

// The slim shape's key set is a contract: the browser's block reconciler and
// the legacy migration detectors (`content LIKE '%"input"%'`) read it, so a key
// that shows up here by accident changes behaviour. Pin it for a block that
// carries nothing optional.
func TestSlimBlocksKeySetIsPinned(t *testing.T) {
	minimal := ContentBlock{Type: "tool_use", Name: "Read", ID: "t1", Done: true, Input: map[string]any{"a": 1}, Output: "o", Queued: true, NotFoundThisRun: true}
	data, err := json.Marshal(SlimBlocks([]ContentBlock{minimal}))
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var list []map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	got := make([]string, 0, len(list[0]))
	for k := range list[0] {
		got = append(got, k)
	}
	sort.Strings(got)
	want := []string{"done", "id", "name", "type"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("slim keys = %v, want %v", got, want)
	}
}

// Every tool_use block is slimmed (its input/output live in chat_tool_calls);
// every other block type is passed through unchanged — thinking text and card
// payloads included (a card renders straight from the block and never gets a
// chat_tool_calls row).
func TestSlimBlocksKeepsCardPayloadAndNonToolBlocks(t *testing.T) {
	askPrompt := ContentBlock{Type: "tool_use", Name: "AskUserQuestion", ID: "ask-1", Done: true, Input: map[string]any{"questions": []any{}}}
	askCard := ContentBlock{
		Type: "card", ID: "elic_1", Name: "ask", Done: true,
		Input: map[string]any{"questions": []any{}}, CardPresentation: "dialog", CardChannel: "waiter",
	}
	thinking := ContentBlock{Type: "thinking", Text: "reasoning", ThinkID: "th_x", Done: true}
	card := ContentBlock{Type: "card", ID: "card-1", Name: "todo", Input: map[string]any{"id": 1}, Text: "待办 #1", Done: true}
	textBlock := ContentBlock{Type: "text", Text: "hello"}

	data, err := json.Marshal(SlimBlocks([]ContentBlock{askPrompt, askCard, thinking, card, textBlock}))
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var list []map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(list) != 5 {
		t.Fatalf("slim list length = %d, want 5", len(list))
	}
	if _, ok := list[0]["input"]; ok {
		t.Error("a tool_use block is slimmed: its input lives in chat_tool_calls")
	}
	if list[1]["presentation"] != "dialog" || list[1]["channel"] != "waiter" {
		t.Errorf("the planted card's presentation/channel must survive: %v", list[1])
	}
	if _, ok := list[1]["input"]; !ok {
		t.Error("a card block's payload must survive SlimBlocks untouched")
	}
	if list[2]["text"] != "reasoning" || list[2]["think_id"] != "th_x" {
		t.Errorf("thinking block changed: %v", list[2])
	}
	if list[3]["text"] != "待办 #1" || list[3]["name"] != "todo" {
		t.Errorf("card block changed: %v", list[3])
	}
	if _, ok := list[3]["input"]; !ok {
		t.Error("a card block's payload must survive SlimBlocks untouched")
	}
	if list[4]["text"] != "hello" {
		t.Errorf("text block changed: %v", list[4])
	}
}

func TestContentBlockTextMarshalFull(t *testing.T) {
	// text blocks should serialize normally (full content)
	block := ContentBlock{
		Type: "text",
		Text: "Hello world",
	}

	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if parsed["type"] != "text" {
		t.Errorf("expected type=text, got %v", parsed["type"])
	}
	if parsed["text"] != "Hello world" {
		t.Errorf("expected text='Hello world', got %v", parsed["text"])
	}
}

func TestContentBlockUnmarshalOldFormat(t *testing.T) {
	// Old format with input/output should still deserialize correctly
	raw := `{"type":"tool_use","name":"Read","id":"t1","input":{"file_path":"/a.go"},"output":"contents","status":"success","done":true}`

	var block ContentBlock
	if err := json.Unmarshal([]byte(raw), &block); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if block.Type != "tool_use" {
		t.Errorf("expected type=tool_use, got %s", block.Type)
	}
	if block.Name != "Read" {
		t.Errorf("expected name=Read, got %s", block.Name)
	}
	if block.Input["file_path"] != "/a.go" {
		t.Errorf("expected input file_path=/a.go, got %v", block.Input["file_path"])
	}
	if block.Output != "contents" {
		t.Errorf("expected output=contents, got %s", block.Output)
	}
}

func TestContentBlockSlimUnmarshal(t *testing.T) {
	// Slim format (no input/output) should deserialize with nil input
	raw := `{"type":"tool_use","name":"Bash","id":"t2","status":"success","done":true,"summary":"ls -la"}`

	var block ContentBlock
	if err := json.Unmarshal([]byte(raw), &block); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if block.Name != "Bash" {
		t.Errorf("expected name=Bash, got %s", block.Name)
	}
	if block.Summary != "ls -la" {
		t.Errorf("expected summary=ls -la, got %s", block.Summary)
	}
	if block.Input != nil {
		t.Errorf("expected nil input for slim format, got %v", block.Input)
	}
}

func TestContentBlockToolUseMarshalIncludesDurationMs(t *testing.T) {
	// duration_ms should survive slim serialization so the frontend can display it
	block := ContentBlock{
		Type:       "tool_use",
		Name:       "Bash",
		ID:         "t-dur",
		Done:       true,
		Summary:    "ls -la",
		DurationMs: 5200,
	}

	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["duration_ms"] != float64(5200) {
		t.Errorf("expected duration_ms=5200, got %v", parsed["duration_ms"])
	}

	// Zero duration is omitted
	zero := ContentBlock{Type: "tool_use", Name: "Read", ID: "t-z", Done: true}
	zeroData, err := json.Marshal(zero)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var zeroParsed map[string]any
	if err := json.Unmarshal(zeroData, &zeroParsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, ok := zeroParsed["duration_ms"]; ok {
		t.Error("duration_ms should be omitted when 0")
	}
}

func TestContentBlockInteractiveToolMarshalWithInput(t *testing.T) {
	// AskUserQuestion blocks should serialize WITH input for frontend rendering
	block := ContentBlock{
		Type:  "tool_use",
		Name:  "AskUserQuestion",
		ID:    "ask-123",
		Input: map[string]any{"questions": []map[string]any{{"question": "Which approach?", "options": []map[string]any{{"label": "A"}}}}},
		Done:  true,
	}

	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	// Should include input
	if _, ok := parsed["input"]; !ok {
		t.Error("AskUserQuestion should include input in serialization")
	}
	input, _ := parsed["input"].(map[string]any)
	if input == nil {
		t.Fatal("input should not be nil")
	}
	questions, _ := input["questions"].([]any)
	if len(questions) != 1 {
		t.Errorf("expected 1 question, got %d", len(questions))
	}
}

// A card block serializes its payload in full (the platform card carries the
// questions / options the renderer draws from).
func TestContentBlockCardMarshalWithInput(t *testing.T) {
	block := ContentBlock{
		Type:        "card",
		Name:        "confirm",
		ID:          "card-1",
		Input:       map[string]any{"title": "删除任务", "options": []any{}},
		Text:        "需要你确认",
		Done:        true,
		CardState:   "settled",
		CardChannel: "waiter",
		CardAnswers: []CardAnswer{{ID: "decision", Selected: []string{"allow"}}},
	}

	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, ok := parsed["input"]; !ok {
		t.Error("a card block must serialize its input")
	}
	if parsed["state"] != "settled" || parsed["channel"] != "waiter" {
		t.Errorf("card state/channel lost: %v", parsed)
	}
	if _, ok := parsed["answers"]; !ok {
		t.Error("card answers must serialize")
	}
}

func TestContentBlockRegularToolFullMarshalThenExplicitSlim(t *testing.T) {
	// A regular tool_use block marshals in full; SlimBlocks is the opt-in slim
	// shape (and it drops exactly input/output).
	block := ContentBlock{
		Type:   "tool_use",
		Name:   "Read",
		ID:     "t3",
		Input:  map[string]any{"file_path": "/test.go"},
		Output: "contents",
		Done:   true,
	}

	data, err := json.Marshal(block)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if _, ok := parsed["input"]; !ok {
		t.Error("a full marshal must include input")
	}
	if parsed["output"] != "contents" {
		t.Errorf("a full marshal must include output, got %v", parsed["output"])
	}

	slimData, err := json.Marshal(SlimBlocks([]ContentBlock{block}))
	if err != nil {
		t.Fatalf("slim marshal failed: %v", err)
	}
	var slimList []map[string]any
	if err := json.Unmarshal(slimData, &slimList); err != nil {
		t.Fatalf("slim unmarshal failed: %v", err)
	}
	if _, ok := slimList[0]["input"]; ok {
		t.Error("the slim shape must not carry input")
	}
	if _, ok := slimList[0]["output"]; ok {
		t.Error("the slim shape must not carry output")
	}
}

func TestChatMessageUnmarshalNewFilesFormat(t *testing.T) {
	raw := `{"role":"user","content":"hello","files":[{"path":"/src","isDir":true},{"path":"/main.go","isDir":false}]}`
	var msg ChatMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("unmarshal new format: %v", err)
	}
	if len(msg.Files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(msg.Files))
	}
	if msg.Files[0].Path != "/src" || !msg.Files[0].IsDir {
		t.Errorf("file[0] = %+v, want {Path:/src, IsDir:true}", msg.Files[0])
	}
	if msg.Files[1].Path != "/main.go" || msg.Files[1].IsDir {
		t.Errorf("file[1] = %+v, want {Path:/main.go, IsDir:false}", msg.Files[1])
	}
}

func TestChatMessageUnmarshalNoFiles(t *testing.T) {
	raw := `{"role":"user","content":"hello"}`
	var msg ChatMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		t.Fatalf("unmarshal no files: %v", err)
	}
	if msg.Files != nil {
		t.Errorf("expected nil files, got %v", msg.Files)
	}
}

// TestFileEntryUnmarshalLocators pins the wire shape of quote source locators.
//
// Regression history: these used to be one flat field per source
// (`meetingToken`, `mailId`, …), and the client has always sent them. A missing
// field or a missing json tag dropped them at the decode boundary — the quote
// reloaded with no jump target and the AI never learned which meeting it came
// from.
//
// They are now one open bag, so the thing worth pinning is that an arbitrary
// key survives BOTH directions. The bag is what makes a new source need zero
// backend changes; if this test could only round-trip a fixed list of keys, the
// bag would be pointless.
func TestFileEntryUnmarshalLocators(t *testing.T) {
	raw := `{"path":"会议纪要","kind":"quote","id":"q1","text":"决议：合并","language":"meeting",
		"locators":{"meeting":"tok-9","dir":".clawbench/notes/2026-11-05-1430","future":"whatever"}}`
	var f FileEntry
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		t.Fatalf("unmarshal quote entry: %v", err)
	}
	if got := f.Locators["meeting"]; got != "tok-9" {
		t.Fatalf(`Locators["meeting"] = %q, want %q`, got, "tok-9")
	}
	if got := f.Locators["future"]; got != "whatever" {
		t.Fatalf(`Locators["future"] = %q — an unknown key must survive, or new sources need backend changes`, got)
	}

	// It must survive re-encoding too: the entry is persisted as JSON in
	// chat_history.files / queued_messages.files, so a missing json tag here
	// would lose it on the way back out.
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(out), `"meeting":"tok-9"`) {
		t.Fatalf("re-encoded entry lost the meeting locator: %s", out)
	}
}

// An entry with no meeting token must not grow a stray empty key: the field is
// omitempty, and a `"meetingToken":""` on every file attachment would be noise
// in the persisted JSON.
func TestFileEntryMeetingTokenOmittedWhenEmpty(t *testing.T) {
	out, err := json.Marshal(FileEntry{Path: "/a.go"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(out), "meetingToken") {
		t.Fatalf("empty meeting token must be omitted, got %s", out)
	}
}

// TestDedupeFileEntries pins the identity rule the queue endpoint relies on.
//
// The regression it guards: the same upload arrives through BOTH channels
// (legacy filePaths + structured files) and the endpoint concatenated them, so
// a queued message stored one duplicate per send and its bubble rendered the
// same image twice, then three times as the queue advanced.
func TestDedupeFileEntries(t *testing.T) {
	t.Run("identical whole-file entries collapse to one", func(t *testing.T) {
		in := []FileEntry{
			{Path: "/p/.clawbench/uploads/a.png"},
			{Path: "/p/.clawbench/uploads/a.png"},
			{Path: "/p/.clawbench/uploads/a.png"},
		}
		got := DedupeFileEntries(in)
		if len(got) != 1 {
			t.Fatalf("want 1 entry, got %d: %+v", len(got), got)
		}
		if got[0].Path != "/p/.clawbench/uploads/a.png" {
			t.Errorf("unexpected survivor: %+v", got[0])
		}
	})

	t.Run("distinct line ranges of one path are separate attachments", func(t *testing.T) {
		in := []FileEntry{
			{Path: "/p/a.go"},
			{Path: "/p/a.go", StartLine: 10, EndLine: 20},
			{Path: "/p/a.go", StartLine: 30, EndLine: 40},
			{Path: "/p/a.go", StartLine: 10, EndLine: 20},
		}
		got := DedupeFileEntries(in)
		if len(got) != 3 {
			t.Fatalf("want 3 entries (whole file + two ranges), got %d: %+v", len(got), got)
		}
	})

	t.Run("URLs key on address, not label", func(t *testing.T) {
		in := []FileEntry{
			{Path: "acme/widgets#1", Kind: "url", URL: "https://github.com/acme/widgets/issues/1"},
			{Path: "renamed label", Kind: "url", URL: "https://github.com/acme/widgets/issues/1"},
		}
		got := DedupeFileEntries(in)
		if len(got) != 1 {
			t.Fatalf("want 1 entry, got %d: %+v", len(got), got)
		}
		if got[0].Path != "acme/widgets#1" {
			t.Errorf("dedupe must keep the FIRST occurrence, got %q", got[0].Path)
		}
	})

	t.Run("quotes with different text survive", func(t *testing.T) {
		in := []FileEntry{
			{Kind: "quote", ID: "q1", Path: "/p/a.go", Text: "alpha"},
			{Kind: "quote", ID: "q1", Path: "/p/a.go", Text: "beta"},
			{Kind: "quote", ID: "q1", Path: "/p/a.go", Text: "alpha"},
		}
		got := DedupeFileEntries(in)
		if len(got) != 2 {
			t.Fatalf("want 2 entries, got %d: %+v", len(got), got)
		}
	})

	t.Run("order is preserved and a single entry is returned untouched", func(t *testing.T) {
		one := []FileEntry{{Path: "/p/b.go"}}
		if got := DedupeFileEntries(one); len(got) != 1 || got[0].Path != "/p/b.go" {
			t.Fatalf("single entry must pass through, got %+v", got)
		}
		if got := DedupeFileEntries(nil); got != nil {
			t.Fatalf("nil must stay nil, got %+v", got)
		}
	})
}

func TestPathsFromFileEntries(t *testing.T) {
	paths := PathsFromFileEntries([]FileEntry{{Path: "/a.go"}, {Path: "/src", IsDir: true}})
	if len(paths) != 2 || paths[0] != "/a.go" || paths[1] != "/src" {
		t.Errorf("expected [/a.go /src], got %v", paths)
	}
	if PathsFromFileEntries(nil) != nil {
		t.Error("expected nil for nil input")
	}
}
