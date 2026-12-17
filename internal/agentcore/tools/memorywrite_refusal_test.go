package tools

import (
	"errors"
	"strings"
	"testing"
)

// memory_write's refusals are the contract: the rules that keep a memory
// trustworthy (a subject, a quote, a length, the store's own check) live in
// code, so each one is asserted by message and by nothing being written.

// A run with no memory store must say so rather than panic on a nil interface.
func TestMemoryWrite_NilStoreIsRefused(t *testing.T) {
	res := (MemoryWriteTool{}).Run(Env{}, mustArgs(t, map[string]any{"action": "list"}))
	if !res.IsError || !strings.Contains(res.Text, "记忆存储未就绪") {
		t.Fatalf("a nil store must be refused, got %q", res.Text)
	}
}

func TestMemoryWrite_SpecAndMetadata(t *testing.T) {
	spec := MemoryWriteTool{}.Spec()
	if spec.Name != toolMemoryWriteName {
		t.Errorf("spec name = %q, want %q", spec.Name, toolMemoryWriteName)
	}
	if strings.TrimSpace(spec.Description) == "" {
		t.Error("the spec must describe the tool")
	}
	props := ArgsKeys(spec)
	for _, name := range []string{argAction, argKind, argSubject, "content", argQuote, argMessageID, argID, "reason"} {
		if _, ok := props[name]; !ok {
			t.Errorf("the spec must declare %q", name)
		}
	}
	if (MemoryWriteTool{}).Name() != toolMemoryWriteName {
		t.Error("Name() must match the spec name")
	}
	if (MemoryWriteTool{}).Snippet() == "" {
		t.Error("the tool must carry a snippet")
	}
	if len((MemoryWriteTool{}).Guidelines()) == 0 {
		t.Error("the tool must carry its guidelines")
	}
}

// The action defaults to add: a call that names no action must not fall through
// to a refusal or to a list.
func TestMemoryWrite_EmptyActionDefaultsToAdd(t *testing.T) {
	store := &fakeMemoryStore{}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"subject": "端口", "content": "服务端口是 20000。", "quote": "端口还是 20000",
	}))
	if res.IsError {
		t.Fatalf("an empty action must default to add, got %q", res.Text)
	}
	if len(store.added) != 1 {
		t.Fatalf("the fact must be handed to the store, got %d writes", len(store.added))
	}
	// The scope, project and session come from the TOOL, never from the model.
	fact := store.added[0]
	if fact.Scope != "project" || fact.ProjectID != 7 || fact.SessionID != "s1" {
		t.Errorf("scope/project/session must come from the tool: %+v", fact)
	}
	if fact.Confidence != "fact" {
		t.Errorf("confidence = %q, want fact", fact.Confidence)
	}
	// The id must be in the TEXT: the self-check needs it to archive the entry
	// it just wrote.
	if !strings.Contains(res.Text, "mem-1") {
		t.Errorf("the result text must carry the id, got %q", res.Text)
	}
	if res.Display != "mem-1" {
		t.Errorf("Display = %q, want the id", res.Display)
	}
}

func TestMemoryWrite_AddRequiresSubjectContentAndQuote(t *testing.T) {
	store := &fakeMemoryStore{}
	tool := memoryTool(store)

	noSubject := tool.Run(Env{}, mustArgs(t, map[string]any{"content": "x", "quote": "y"}))
	if !noSubject.IsError || !strings.Contains(noSubject.Text, "subject is required") {
		t.Errorf("a missing subject must be refused, got %q", noSubject.Text)
	}
	noContent := tool.Run(Env{}, mustArgs(t, map[string]any{"subject": "s", "quote": "y"}))
	if !noContent.IsError || !strings.Contains(noContent.Text, "content is required") {
		t.Errorf("a missing content must be refused, got %q", noContent.Text)
	}
	noQuote := tool.Run(Env{}, mustArgs(t, map[string]any{"subject": "s", "content": "c"}))
	if !noQuote.IsError || !strings.Contains(noQuote.Text, "quote is required") {
		t.Errorf("a missing quote must be refused, got %q", noQuote.Text)
	}
	if len(store.added) != 0 {
		t.Fatal("a refused add must not reach the store")
	}
}

func TestMemoryWrite_AddRefusesOverlongSubjectAndContent(t *testing.T) {
	store := &fakeMemoryStore{}
	tool := memoryTool(store)

	longSubject := tool.Run(Env{}, mustArgs(t, map[string]any{
		"subject": strings.Repeat("主", memorySubjectRunes+1),
		"content": "c", "quote": "q",
	}))
	if !longSubject.IsError || !strings.Contains(longSubject.Text, "over the") {
		t.Errorf("an overlong subject must be refused, got %q", longSubject.Text)
	}
	longContent := tool.Run(Env{}, mustArgs(t, map[string]any{
		"subject": "s",
		"content": strings.Repeat("句", memoryContentRunes+1),
		"quote":   "q",
	}))
	if !longContent.IsError || !strings.Contains(longContent.Text, "over the") {
		t.Errorf("an overlong content must be refused, got %q", longContent.Text)
	}
	if len(store.added) != 0 {
		t.Fatal("a refused add must not reach the store")
	}
}

// The store's own Check runs BEFORE Add so the model gets the store's reason
// (capacity, a secret in the text) instead of a write failure.
func TestMemoryWrite_StoreCheckRunsBeforeAdd(t *testing.T) {
	store := &fakeMemoryStore{checkErr: errors.New("记忆已满（20 条）")}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"subject": "s", "content": "c", "quote": "q",
	}))
	if !res.IsError || !strings.Contains(res.Text, "记忆已满") {
		t.Fatalf("the store's reason must come back verbatim, got %q", res.Text)
	}
	if len(store.added) != 0 {
		t.Fatal("Add must not run after Check refused")
	}
}

func TestMemoryWrite_AddFailureIsReported(t *testing.T) {
	store := &fakeMemoryStore{addErr: errors.New("write failed")}
	res := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{
		"subject": "s", "content": "c", "quote": "q",
	}))
	if !res.IsError || !strings.Contains(res.Text, "write failed") {
		t.Fatalf("an Add failure must be reported, got %q", res.Text)
	}
}

func TestMemoryWrite_ListEmptyAndError(t *testing.T) {
	empty := memoryTool(&fakeMemoryStore{}).Run(Env{}, mustArgs(t, map[string]any{"action": "list"}))
	if empty.IsError {
		t.Fatalf("an empty list is not an error, got %q", empty.Text)
	}
	if !strings.Contains(empty.Text, "还没有") {
		t.Errorf("an empty list must say so, got %q", empty.Text)
	}
	if empty.Display != "0 memories" {
		t.Errorf("Display = %q, want 0 memories", empty.Display)
	}

	store := &fakeMemoryStore{listLines: []string{"a", "b"}}
	got := memoryTool(store).Run(Env{}, mustArgs(t, map[string]any{"action": "list"}))
	if got.IsError {
		t.Fatalf("a non-empty list must succeed, got %q", got.Text)
	}
	if !strings.Contains(got.Text, "a\nb") {
		t.Errorf("the entries must be joined one per line, got %q", got.Text)
	}
	if got.Display != "2 memories" {
		t.Errorf("Display = %q, want 2 memories", got.Display)
	}

	failing := memoryTool(&fakeMemoryStore{listErr: errors.New("db gone")})
	res := failing.Run(Env{}, mustArgs(t, map[string]any{"action": "list"}))
	if !res.IsError || !strings.Contains(res.Text, "读取已有记忆失败") {
		t.Fatalf("a list failure must be reported, got %q", res.Text)
	}
}

func TestMemoryWrite_ArchiveRequiresIDAndReportsFailure(t *testing.T) {
	store := &fakeMemoryStore{}
	tool := memoryTool(store)

	noID := tool.Run(Env{}, mustArgs(t, map[string]any{"action": "archive"}))
	if !noID.IsError || !strings.Contains(noID.Text, "id is required for archive") {
		t.Errorf("an archive without an id must be refused, got %q", noID.Text)
	}
	ok := tool.Run(Env{}, mustArgs(t, map[string]any{"action": "archive", "id": "mem-9", "reason": "过期了"}))
	if ok.IsError {
		t.Fatalf("a valid archive must succeed, got %q", ok.Text)
	}
	if len(store.archived) != 1 || store.archived[0] != "mem-9" {
		t.Errorf("the store must receive the archive, got %v", store.archived)
	}
	// The message has to say it is NOT a delete: the user can still restore it.
	if !strings.Contains(ok.Text, "不是删除") {
		t.Errorf("the archive result must say it is reversible, got %q", ok.Text)
	}

	failing := memoryTool(&fakeMemoryStore{archiveErr: errors.New("no such memory")})
	res := failing.Run(Env{}, mustArgs(t, map[string]any{"action": "archive", "id": "mem-9"}))
	if !res.IsError || !strings.Contains(res.Text, "no such memory") {
		t.Fatalf("an archive failure must be reported, got %q", res.Text)
	}
}

func TestMemoryWrite_ConfirmRequiresIDAndQuote(t *testing.T) {
	store := &fakeMemoryStore{}
	tool := memoryTool(store)

	noID := tool.Run(Env{}, mustArgs(t, map[string]any{"action": "confirm", "quote": "q"}))
	if !noID.IsError || !strings.Contains(noID.Text, "id is required for confirm") {
		t.Errorf("a confirm without an id must be refused, got %q", noID.Text)
	}
	noQuote := tool.Run(Env{}, mustArgs(t, map[string]any{"action": "confirm", "id": "mem-1"}))
	if !noQuote.IsError || !strings.Contains(noQuote.Text, "quote is required for confirm") {
		t.Errorf("a confirm without a quote must be refused, got %q", noQuote.Text)
	}
	ok := tool.Run(Env{}, mustArgs(t, map[string]any{
		"action": "confirm", "id": "mem-1", "quote": "又说了一遍", "message_id": 7,
	}))
	if ok.IsError {
		t.Fatalf("a valid confirm must succeed, got %q", ok.Text)
	}
	if len(store.confirmed) != 1 || store.confirmed[0] != "mem-1" {
		t.Errorf("the store must receive the confirmation, got %v", store.confirmed)
	}

	failing := memoryTool(&fakeMemoryStore{confirmErr: errors.New("no such memory")})
	res := failing.Run(Env{}, mustArgs(t, map[string]any{"action": "confirm", "id": "m", "quote": "q"}))
	if !res.IsError || !strings.Contains(res.Text, "no such memory") {
		t.Fatalf("a confirm failure must be reported, got %q", res.Text)
	}
}

// An unknown action lists the four that exist, so the model can correct itself
// without another round of guessing.
func TestMemoryWrite_UnknownActionListsTheValidOnes(t *testing.T) {
	res := memoryTool(&fakeMemoryStore{}).Run(Env{}, mustArgs(t, map[string]any{"action": "merge"}))
	if !res.IsError {
		t.Fatal("an unknown action must be refused")
	}
	for _, name := range []string{"add", "list", "archive", "confirm"} {
		if !strings.Contains(res.Text, name) {
			t.Errorf("the refusal must name %q, got %q", name, res.Text)
		}
	}
}

// A malformed payload is a refusal, not a panic.
func TestMemoryWrite_MalformedArgsAreRefused(t *testing.T) {
	res := memoryTool(&fakeMemoryStore{}).Run(Env{}, []byte(`{"action": 5}`))
	if !res.IsError {
		t.Fatal("malformed arguments must be refused")
	}
}

// The tool must never let the model pick the scope: a single conversation
// rewriting every project is exactly what Scope/ProjectID on the tool prevent.
func TestMemoryWrite_SpecDoesNotDeclareAScopeArgument(t *testing.T) {
	props := ArgsKeys(MemoryWriteTool{}.Spec())
	for _, forbidden := range []string{"scope", "project_id", "session_id"} {
		if _, ok := props[forbidden]; ok {
			t.Errorf("the spec must not declare %q: the tool decides it", forbidden)
		}
	}
}
