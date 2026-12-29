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
	if err := store.Archive(string(ScopeProject), 7, id, ""); err != nil {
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

	err := store.Archive(string(ScopeProject), 7, "mem-nope", "")
	if err == nil {
		t.Fatal("archiving an unknown id must fail")
	}
	if !strings.Contains(err.Error(), "没有找到") {
		t.Fatalf("the refusal must say what to do next, got %v", err)
	}
}

// TestMemoryToolStore_ArchiveKeepsTheReason pins the stored note: a memory the
// self-check took back keeps the reason on the entry, so the withdrawal is
// visible (it is archived, not gone).
func TestMemoryToolStore_ArchiveKeepsTheReason(t *testing.T) {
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
	if err := store.Archive(string(ScopeProject), 7, id, "跟已有条目冲突"); err != nil {
		t.Fatalf("Archive: %v", err)
	}
	entries, _ := ListMemory(ScopeProject, 7)
	if len(entries) != 1 {
		t.Fatalf("expected one entry, got %d", len(entries))
	}
	if entries[0].DeletedReason != "跟已有条目冲突" {
		t.Fatalf("the reason must be stored on the entry, got %q", entries[0].DeletedReason)
	}
}

// TestMemoryToolStore_ConfirmBumpsTheCount pins the confirm action against the
// real store: the same thing said again raises the confirmation count and adds
// one more source; the content is untouched.
func TestMemoryToolStore_ConfirmBumpsTheCount(t *testing.T) {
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
	if err := store.Confirm(string(ScopeProject), 7, id, "s2", "还是 .clawbench-web", 200); err != nil {
		t.Fatalf("Confirm: %v", err)
	}

	entries, _ := ListMemory(ScopeProject, 7)
	if len(entries) != 1 {
		t.Fatalf("a confirmation must not add a second entry: %d entries", len(entries))
	}
	e := entries[0]
	if e.ConfirmedCount != 2 {
		t.Fatalf("the confirmation count must go up: got %d", e.ConfirmedCount)
	}
	if e.Content != "构建产物输出到 .clawbench-web/。" {
		t.Fatalf("the content must not change on a confirm: %q", e.Content)
	}
	if len(e.Sources) != 2 {
		t.Fatalf("the confirmation must add one more source: %d sources", len(e.Sources))
	}
}

// TestMemoryToolStore_ConfirmSameMessageTwiceIsOneConfirmation pins that a
// retried pass cannot inflate the count: the same session+message is counted
// once.
func TestMemoryToolStore_ConfirmSameMessageTwiceIsOneConfirmation(t *testing.T) {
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
	for range 2 {
		if err := store.Confirm(string(ScopeProject), 7, id, "s2", "还是 .clawbench-web", 200); err != nil {
			t.Fatalf("Confirm: %v", err)
		}
	}
	entries, _ := ListMemory(ScopeProject, 7)
	if entries[0].ConfirmedCount != 2 {
		t.Fatalf("the same message twice must count once: got %d", entries[0].ConfirmedCount)
	}
}

// TestMemoryToolStore_PinnedIsLocked pins the 图钉 lock on the AI's path: the
// agent can neither archive a pinned memory nor revise it through a
// same-subject add, and the listing marks it so the model knows to skip it.
func TestMemoryToolStore_PinnedIsLocked(t *testing.T) {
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
	if _, err := SetMemoryPinned(ScopeProject, 7, id, true, nowFixture()); err != nil {
		t.Fatalf("SetMemoryPinned: %v", err)
	}

	// archive 被拒，错误里说清是钉住了。
	if err := store.Archive(string(ScopeProject), 7, id, "过时了"); err == nil || !strings.Contains(err.Error(), "钉住") {
		t.Fatalf("archiving a pinned memory must be refused with the pin reason, got %v", err)
	}
	// 同主题替换被 Check 拦下。
	fact := tools.MemoryFact{
		Scope: string(ScopeProject), ProjectID: 7, Kind: string(MemoryFact),
		Subject: "产物目录", Content: "构建产物输出到 dist/。",
		SessionID: "s1", MessageID: 2, Quote: "dist",
	}
	if err := store.Check(fact); err == nil || !strings.Contains(err.Error(), "钉住") {
		t.Fatalf("a same-subject rewrite of a pinned memory must be refused, got %v", err)
	}
	// 列表里带标记，内容没变。
	lines, _ := store.List(string(ScopeProject), 7)
	if len(lines) != 1 || !strings.Contains(lines[0], "已钉住") {
		t.Fatalf("the listing must mark the pinned entry: %v", lines)
	}
	entries, _ := ListMemory(ScopeProject, 7)
	if entries[0].Content != "构建产物输出到 .clawbench-web/。" {
		t.Fatalf("a pinned memory's content must not change: %q", entries[0].Content)
	}
}

// The confirm card needs the entry's subject from its id: the adapter answers
// it through the store, not through a second copy of the lookup.
func TestMemoryToolStore_SubjectNamesTheEntry(t *testing.T) {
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
	if subject, ok := store.Subject(string(ScopeProject), 7, id); !ok || subject != "产物目录" {
		t.Fatalf("Subject must name the entry, got %q %v", subject, ok)
	}
	if _, ok := store.Subject(string(ScopeProject), 7, "mem-nope"); ok {
		t.Fatal("an unknown id must not resolve")
	}
}
