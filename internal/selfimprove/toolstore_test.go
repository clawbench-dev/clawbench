package selfimprove

import (
	"strings"
	"testing"

	"clawbench/internal/agentcore/tools"
)

// The adapter is where the memory tool reaches the STORE's rules. These tests
// pin the two that already existed and must keep applying when the agent
// writes: the secret filter and the read-before-write listing.

func TestMemoryToolStore_AddAndList(t *testing.T) {
	useTempDataDir(t)
	store := NewMemoryToolStore()

	id, err := store.Add(tools.MemoryFact{
		Scope:     string(ScopeProject),
		ProjectID: 7,
		Kind:      string(MemoryFact),
		Subject:   "产物目录",
		Content:   "前端构建产物必须输出到 .clawbench-web/。",
		SessionID: "s1",
		MessageID: 42,
		Quote:     "产物目录必须叫 .clawbench-web",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if id == "" {
		t.Fatal("Add must return the new entry's id")
	}

	lines, err := store.List(string(ScopeProject), 7)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("expected one live memory, got %d: %v", len(lines), lines)
	}
	if !strings.Contains(lines[0], ".clawbench-web") {
		t.Fatalf("the listing must show the memory: %q", lines[0])
	}
	// The source must have been recorded with the entry.
	entries, _ := ListMemory(ScopeProject, 7)
	if len(entries) != 1 || len(entries[0].Sources) != 1 {
		t.Fatalf("the memory must carry its source: %+v", entries)
	}
	if entries[0].Sources[0].MessageID != 42 || entries[0].Sources[0].Quote == "" {
		t.Fatalf("the source must name the message and the quote: %+v", entries[0].Sources[0])
	}
}

// TestMemoryToolStore_SameSubjectReplaces pins the store's rule on the adapter:
// the same subject replaces rather than adding a second entry.
func TestMemoryToolStore_SameSubjectReplaces(t *testing.T) {
	useTempDataDir(t)
	store := NewMemoryToolStore()

	first := tools.MemoryFact{
		Scope: string(ScopeProject), ProjectID: 7, Kind: string(MemoryFact),
		Subject: "产物目录", Content: "构建产物输出到 web/。",
		SessionID: "s1", MessageID: 1, Quote: "web",
	}
	second := first
	second.Content = "构建产物输出到 .clawbench-web/。"

	if _, err := store.Add(first); err != nil {
		t.Fatalf("first Add: %v", err)
	}
	if _, err := store.Add(second); err != nil {
		t.Fatalf("second Add: %v", err)
	}

	entries, _ := ListMemory(ScopeProject, 7)
	if len(entries) != 1 {
		t.Fatalf("same subject must replace, not append: %d entries", len(entries))
	}
	if !strings.Contains(entries[0].Content, ".clawbench-web") {
		t.Fatalf("the replacement content must be the live one: %q", entries[0].Content)
	}
	if entries[0].Version != 2 {
		t.Fatalf("a replacement must bump the version, got %d", entries[0].Version)
	}
}

// TestMemoryToolStore_CheckRefusesASecret pins the secret filter that already
// existed: a model can quote a key back at us, so the server checks again.
func TestMemoryToolStore_CheckRefusesASecret(t *testing.T) {
	useTempDataDir(t)
	store := NewMemoryToolStore()

	fact := tools.MemoryFact{
		Scope: string(ScopeProject), ProjectID: 7, Kind: string(MemoryFact),
		Subject: "密钥", Content: "API key 是 sk-abcdef123456",
		SessionID: "s1", MessageID: 1, Quote: "sk-abcdef123456",
	}
	if err := store.Check(fact); err == nil {
		t.Fatal("a fact carrying a secret must be refused")
	}
}

// TestMemoryToolStore_ArchiveTakesItOutOfThePrompt pins archive: the entry
// leaves injection but stays on disk (it can be restored).
func TestMemoryToolStore_ArchiveTakesItOutOfThePrompt(t *testing.T) {
	useTempDataDir(t)
	store := NewMemoryToolStore()

	id, err := store.Add(tools.MemoryFact{
		Scope: string(ScopeProject), ProjectID: 7, Kind: string(MemoryFact),
		Subject: "产物目录", Content: "构建产物输出到 .clawbench-web/。",
		SessionID: "s1", MessageID: 1, Quote: ".clawbench-web",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := store.Archive(string(ScopeProject), 7, id); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	lines, _ := store.List(string(ScopeProject), 7)
	if len(lines) != 0 {
		t.Fatalf("an archived memory must leave the listing: %v", lines)
	}
	// Still on disk: archive is not delete.
	entries, _ := ListMemory(ScopeProject, 7)
	if len(entries) != 1 || !entries[0].Archived() {
		t.Fatalf("an archived entry must stay on disk, marked archived: %+v", entries)
	}
}

// TestMemoryToolStore_ArchiveUnknownIDNamesTheList pins that a bad id is a
// readable refusal rather than a bare error.
func TestMemoryToolStore_ArchiveUnknownIDNamesTheList(t *testing.T) {
	useTempDataDir(t)
	store := NewMemoryToolStore()

	err := store.Archive(string(ScopeProject), 7, "mem-nope")
	if err == nil {
		t.Fatal("archiving an unknown id must fail")
	}
	if !strings.Contains(err.Error(), "没有找到") {
		t.Fatalf("the refusal must say what to do next, got %v", err)
	}
}
