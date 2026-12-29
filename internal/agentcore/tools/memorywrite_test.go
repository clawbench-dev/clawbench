package tools

import (
	"fmt"
	"strings"
	"testing"
)

// memory_write is the memory half of skill_write: every rule that keeps a memory
// trustworthy is enforced here rather than asked for in a prompt. The tests
// assert the REFUSALS, because a refusal that lets the write through is a
// memory in every later prompt.

// fakeMemoryStore is a MemoryStore that records what it was asked to do.
type fakeMemoryStore struct {
	added          []MemoryFact
	archived       []string
	archiveReasons []string
	confirmed      []string
	confirmQuotes  []string
	listLines      []string
	subjects       map[string]string
	listErr        error
	checkErr       error
	addErr         error
	archiveErr     error
	confirmErr     error
}

func (f *fakeMemoryStore) Add(fact MemoryFact) (string, error) {
	if f.addErr != nil {
		return "", f.addErr
	}
	f.added = append(f.added, fact)
	return fmt.Sprintf("mem-%d", len(f.added)), nil
}

func (f *fakeMemoryStore) Archive(scope string, projectID int64, id, reason string) error {
	if f.archiveErr != nil {
		return f.archiveErr
	}
	f.archived = append(f.archived, id)
	f.archiveReasons = append(f.archiveReasons, reason)
	return nil
}

func (f *fakeMemoryStore) Confirm(scope string, projectID int64, id, sessionID, quote string, messageID int64) error {
	if f.confirmErr != nil {
		return f.confirmErr
	}
	f.confirmed = append(f.confirmed, id)
	f.confirmQuotes = append(f.confirmQuotes, quote)
	return nil
}

func (f *fakeMemoryStore) List(scope string, projectID int64) ([]string, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listLines, nil
}

func (f *fakeMemoryStore) Check(fact MemoryFact) error { return f.checkErr }

func (f *fakeMemoryStore) Subject(_ string, _ int64, id string) (string, bool) {
	subject, ok := f.subjects[id]
	return subject, ok
}

func memoryTool(store *fakeMemoryStore) MemoryWriteTool {
	return MemoryWriteTool{Store: store, Scope: "project", ProjectID: 7, SessionID: "s1"}
}

// TestMemoryWrite_AddsWithAQuote pins the happy path: a memory with a subject,
// a sentence and a quote is stored, and the quote is the source.
func TestMemoryWrite_AddsWithAQuote(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action":     "add",
		"kind":       "fact",
		"subject":    "测试命令",
		"content":    "本机前端单测用 npx vitest 跑。",
		"quote":      "用 npx vitest 跑就行",
		"message_id": 168,
	}))
	if res.IsError {
		t.Fatalf("a valid memory must be stored, got %q", res.Text)
	}
	if len(store.added) != 1 {
		t.Fatalf("expected one stored memory, got %d", len(store.added))
	}
	fact := store.added[0]
	if fact.SessionID != "s1" || fact.MessageID != 168 || fact.Quote == "" {
		t.Fatalf("the source must carry the session, the message and the quote: %+v", fact)
	}
	if fact.Scope != "project" || fact.ProjectID != 7 {
		t.Fatalf("the scope must come from the run, not the model: %+v", fact)
	}
}

// TestMemoryWrite_RequiresAQuote pins that a memory without the user's own
// words is refused: that quote is what a human checks it against.
func TestMemoryWrite_RequiresAQuote(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action":  "add",
		"subject": "测试命令",
		"content": "本机前端单测用 npx vitest 跑。",
	}))
	if !res.IsError || !strings.Contains(res.Text, "quote is required") {
		t.Fatalf("a memory without a quote must be refused, got %q", res.Text)
	}
	if len(store.added) != 0 {
		t.Fatal("nothing may be stored on a refusal")
	}
}

// TestMemoryWrite_RefusesOverlongContent pins the 80-character cap: a memory is
// injected into every prompt, so it stays one sentence.
func TestMemoryWrite_RefusesOverlongContent(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action":  "add",
		"subject": "测试命令",
		"content": strings.Repeat("字", memoryContentRunes+1),
		"quote":   "原话",
	}))
	if !res.IsError || !strings.Contains(res.Text, "character limit") {
		t.Fatalf("an overlong memory must be refused, got %q", res.Text)
	}
	if len(store.added) != 0 {
		t.Fatal("nothing may be stored on a refusal")
	}
}

// TestMemoryWrite_StoreCheckFailureIsShared pins that the store's own refusals
// (a secret in the text, a full scope) reach the model verbatim rather than as
// a write error.
func TestMemoryWrite_StoreCheckFailureIsShared(t *testing.T) {
	store := &fakeMemoryStore{checkErr: fmt.Errorf("这条记忆里含有敏感内容（sk-），已丢弃，不要重试。")}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action":  "add",
		"subject": "密钥",
		"content": "API key 是 sk-xxxx",
		"quote":   "sk-xxxx",
	}))
	if !res.IsError || !strings.Contains(res.Text, "敏感内容") {
		t.Fatalf("the store's refusal must reach the model, got %q", res.Text)
	}
	if len(store.added) != 0 {
		t.Fatal("a refused fact must not be stored")
	}
}

// TestMemoryWrite_ListAndArchive pins the two other actions: listing what is
// already stored, and taking one entry out of the prompt by id.
func TestMemoryWrite_ListAndArchive(t *testing.T) {
	store := &fakeMemoryStore{listLines: []string{"- [事实] 产物目录叫 .clawbench-web（主题「产物目录」，确认过 2 次）"}}

	list := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "list"}))
	if list.IsError || !strings.Contains(list.Text, ".clawbench-web") {
		t.Fatalf("list must return the stored entries, got %q", list.Text)
	}

	arch := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "archive", "id": "mem-1"}))
	if arch.IsError {
		t.Fatalf("archiving must succeed, got %q", arch.Text)
	}
	if len(store.archived) != 1 || store.archived[0] != "mem-1" {
		t.Fatalf("the archive target must be the id the model passed: %v", store.archived)
	}

	noID := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "archive"}))
	if !noID.IsError {
		t.Fatal("archiving without an id must be refused")
	}
}

// TestMemoryWrite_UnknownActionIsRefused pins that a typo in the action does not
// silently look like "add".
func TestMemoryWrite_UnknownActionIsRefused(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "delete"}))
	if !res.IsError || !strings.Contains(res.Text, "unknown action") {
		t.Fatalf("an unknown action must be refused, got %q", res.Text)
	}
	if len(store.added) != 0 || len(store.archived) != 0 {
		t.Fatal("an unknown action must change nothing")
	}
}

// TestMemoryWrite_ArchiveKeepsTheReason pins the self-check's withdrawal: a
// memory the review took back carries the reason it gave, so the withdrawal is
// visible on the entry instead of being a silent disappearance.
func TestMemoryWrite_ArchiveKeepsTheReason(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action": "archive",
		"id":     "mem-1",
		"reason": "跟已有条目冲突",
	}))
	if res.IsError {
		t.Fatalf("archive must succeed, got %q", res.Text)
	}
	if len(store.archiveReasons) != 1 || store.archiveReasons[0] != "跟已有条目冲突" {
		t.Fatalf("the reason must reach the store: %v", store.archiveReasons)
	}
}

// TestMemoryWrite_AddReturnsTheID pins that the id of a memory it just wrote
// comes back in the TEXT: the self-check may need to archive that very entry,
// and action=archive needs its id (Display is for the card, not the model).
func TestMemoryWrite_AddReturnsTheID(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action":  "add",
		"subject": "端口",
		"content": "20000 是主服务端口",
		"quote":   "20000 那个就是",
	}))
	if res.IsError {
		t.Fatalf("add must succeed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "mem-1") {
		t.Fatalf("the reply must name the new entry's id so it can be archived, got %q", res.Text)
	}
}

// TestMemoryWrite_ConfirmRecordsAnotherSighting pins the confirm action: the
// same thing said again bumps the entry's count and adds one more source —
// the content stays as it was (a changed statement is a revise, not a confirm).
func TestMemoryWrite_ConfirmRecordsAnotherSighting(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"action":     "confirm",
		"id":         "mem-1",
		"quote":      "还是 .clawbench-web",
		"message_id": 200,
	}))
	if res.IsError {
		t.Fatalf("confirm must succeed, got %q", res.Text)
	}
	if len(store.confirmed) != 1 || store.confirmed[0] != "mem-1" {
		t.Fatalf("the entry to confirm must be the id the model passed: %v", store.confirmed)
	}
	if len(store.confirmQuotes) != 1 || store.confirmQuotes[0] != "还是 .clawbench-web" {
		t.Fatalf("the quote must reach the store: %v", store.confirmQuotes)
	}
}

// TestMemoryWrite_ConfirmNeedsIDAndQuote pins the two refusals: no id means
// nothing to confirm, no quote means a source nobody can check.
func TestMemoryWrite_ConfirmNeedsIDAndQuote(t *testing.T) {
	store := &fakeMemoryStore{}
	noID := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "confirm", "quote": "原话"}))
	if !noID.IsError || !strings.Contains(noID.Text, "id is required") {
		t.Fatalf("confirming without an id must be refused, got %q", noID.Text)
	}
	noQuote := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "confirm", "id": "mem-1"}))
	if !noQuote.IsError || !strings.Contains(noQuote.Text, "quote is required") {
		t.Fatalf("confirming without a quote must be refused, got %q", noQuote.Text)
	}
	if len(store.confirmed) != 0 {
		t.Fatal("a refused confirm must not reach the store")
	}
}
