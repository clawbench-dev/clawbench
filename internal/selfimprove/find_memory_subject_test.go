package selfimprove

import (
	"testing"
	"time"
)

// The confirmation card names the memory being deleted: it needs the entry's
// subject (title) from its id, across the global file and every project file.
func TestFindMemorySubject(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()

	g, _, err := UpsertMemory(memEntry(ScopeGlobal, 0, MemoryFact, "沟通", "先给结论", now), now)
	if err != nil {
		t.Fatalf("UpsertMemory global: %v", err)
	}
	p, _, err := UpsertMemory(memEntry(ScopeProject, 7, MemoryFact, "产物目录", "输出到 .clawbench-web/", now), now)
	if err != nil {
		t.Fatalf("UpsertMemory project: %v", err)
	}

	if got, ok := FindMemorySubject(g.ID); !ok || got != "沟通" {
		t.Fatalf("a global entry must resolve by id, got %q %v", got, ok)
	}
	if got, ok := FindMemorySubject(p.ID); !ok || got != "产物目录" {
		t.Fatalf("a project entry must resolve by id, got %q %v", got, ok)
	}
	if _, ok := FindMemorySubject("mem-does-not-exist"); ok {
		t.Fatal("an unknown id must not resolve")
	}
	if _, ok := FindMemorySubject(""); ok {
		t.Fatal("an empty id must not resolve")
	}
}

// An archived entry still has a subject: the card may name an entry the user
// is about to delete that was already taken out of injection.
func TestFindMemorySubject_ArchivedEntryStillResolves(t *testing.T) {
	useTempDataDir(t)
	now := nowFixture()
	e, _, err := UpsertMemory(memEntry(ScopeProject, 7, MemoryFact, "端口", "20000 是主服务端口", now), now)
	if err != nil {
		t.Fatalf("UpsertMemory: %v", err)
	}
	if err := DeleteMemory(ScopeProject, 7, e.ID, DeletedByAI, "过期了", now.Add(time.Hour)); err != nil {
		t.Fatalf("DeleteMemory: %v", err)
	}
	if got, ok := FindMemorySubject(e.ID); !ok || got != "端口" {
		t.Fatalf("a deleted entry must still resolve, got %q %v", got, ok)
	}
}
