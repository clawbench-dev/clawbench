package compaction

import (
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
)

func toolCall(name, args string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{ToolCall: &llm.ToolCall{ID: "c-" + name, Name: name, Arguments: args}},
	}}
}

// TestExtractFileOps_TracksOnlyReadWriteEdit pins pi's rule: bash is ignored,
// because guessing paths out of a shell line produces wrong entries.
func TestExtractFileOps_TracksOnlyReadWriteEdit(t *testing.T) {
	msgs := []llm.Message{
		toolCall("read", `{"path":"b.txt"}`),
		toolCall("read", `{"path":"a.txt"}`),
		toolCall("write", `{"path":"c.txt","content":"x"}`),
		toolCall("edit", `{"path":"a.txt","old":"x","new":"y"}`),
		toolCall("bash", `{"command":"rm -rf /tmp/whatever"}`),
		toolCall("read", `not json`),
		toolCall("read", `{}`),
	}
	ops := ExtractFileOps(msgs)
	readOnly, modified := ops.lists()
	if strings.Join(readOnly, ",") != "b.txt" {
		t.Fatalf("read-only = %v, want [b.txt] (a.txt was also edited)", readOnly)
	}
	if strings.Join(modified, ",") != "a.txt,c.txt" {
		t.Fatalf("modified = %v, want [a.txt c.txt]", modified)
	}
}

// TestParseAndAppendFileOps_AreCumulative pins the reason the tags exist: the
// previous summary is the only record of the files folded by earlier
// compactions, so a new summary must start from it.
func TestParseAndAppendFileOps_AreCumulative(t *testing.T) {
	previous := "## Goal\nship it\n\n<read-files>\nold/read.txt\nshared.txt\n</read-files>\n\n<modified-files>\nold/edit.txt\n</modified-files>"
	ops := ParseFileOps(previous)
	ops.Merge(FileOps{Read: []string{"new/read.txt", "shared.txt"}, Modified: []string{"shared.txt"}})

	summary := AppendFileOps(StripFileOps(previous), ops)
	if strings.Count(summary, "<read-files>") != 1 || strings.Count(summary, "<modified-files>") != 1 {
		t.Fatalf("each list must appear exactly once, got:\n%s", summary)
	}
	if strings.Contains(summary, "old/read.txt\nshared.txt\n</read-files>") {
		t.Fatal("the old raw block must be replaced, not duplicated")
	}
	for _, want := range []string{"new/read.txt", "old/read.txt", "shared.txt", "old/edit.txt"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("cumulative summary must keep %q, got:\n%s", want, summary)
		}
	}
	// shared.txt moved from read-only to modified: it must appear under exactly
	// one heading, the same rule pi uses.
	readBlock := between(t, summary, readFilesOpen, readFilesClose)
	if strings.Contains(readBlock, "shared.txt") {
		t.Fatalf("a modified file must not stay in read-files, got:\n%s", readBlock)
	}
}

// TestParseFileOps_CutsAnUnclosedBlock pins the safe failure: an unterminated
// tag can only be model output (the code's own blocks are always closed), and
// leaving it would make the newly appended block the second opening tag.
func TestParseFileOps_CutsAnUnclosedBlock(t *testing.T) {
	text := "body\n<read-files>\na.txt\nno close tag"
	if ops := ParseFileOps(text); len(ops.Read) != 0 || len(ops.Modified) != 0 {
		t.Fatalf("a malformed block must yield no ops, got %+v", ops)
	}
	got := StripFileOps(text)
	if strings.Contains(got, "<read-files>") {
		t.Fatalf("the unclosed block must be cut, got %q", got)
	}
	if !strings.Contains(got, "body") {
		t.Fatalf("the text before the block must survive, got %q", got)
	}
}

// TestAppendFileOps_NoFilesLeavesTheSummaryAlone pins that a conversation with
// no file operations does not grow empty tags.
func TestAppendFileOps_NoFilesLeavesTheSummaryAlone(t *testing.T) {
	if got := AppendFileOps("  summary  ", FileOps{}); got != "summary" {
		t.Fatalf("no files must not add tags, got %q", got)
	}
}

func between(t *testing.T, text, open, closeTag string) string {
	t.Helper()
	start := strings.Index(text, open)
	if start < 0 {
		t.Fatalf("missing %s in:\n%s", open, text)
	}
	rest := text[start+len(open):]
	end := strings.Index(rest, closeTag)
	if end < 0 {
		t.Fatalf("missing %s in:\n%s", closeTag, text)
	}
	return rest[:end]
}
