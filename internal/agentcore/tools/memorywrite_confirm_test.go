package tools

import (
	"strings"
	"testing"
)

// TestMemoryWrite_AsksUserBeforeAddAndArchive pins that every memory change in
// an interactive turn waits for the user: a refusal must not touch the store.
func TestMemoryWrite_AsksUserBeforeAddAndArchive(t *testing.T) {
	store := &fakeMemoryStore{}
	tool := memoryTool(store)

	addArgs := mustArgs(t, map[string]any{
		"action":  "add",
		"kind":    "fact",
		"subject": "Windows 打包",
		"content": "Windows 客户端用 npm run build:thin:win 打包。",
		"quote":   "帮我编一个 Windows 客户端",
	})

	denied := &recordingConfirmer{allow: false}
	res := tool.Run(Env{SessionID: "sess-3", Confirm: denied}, addArgs)
	if !res.IsError || !strings.Contains(res.Text, "未获用户确认") {
		t.Fatalf("a denied add must be refused, got %q", res.Text)
	}
	if len(store.added) != 0 {
		t.Fatalf("a denied add must not write to the store, got %d", len(store.added))
	}
	if len(denied.calls) != 1 || denied.calls[0].tool != "memory_write" ||
		denied.calls[0].title != "写入记忆" || denied.calls[0].sessionID != "sess-3" {
		t.Fatalf("the confirm card must name the tool, title and session: %+v", denied.calls)
	}

	allowed := &recordingConfirmer{allow: true}
	res = tool.Run(Env{SessionID: "sess-3", Confirm: allowed}, addArgs)
	if res.IsError {
		t.Fatalf("an allowed add must succeed, got %q", res.Text)
	}
	if len(store.added) != 1 {
		t.Fatalf("an allowed add must write one memory, got %d", len(store.added))
	}

	archiveArgs := mustArgs(t, map[string]any{"action": "archive", "id": "mem-1", "reason": "过期了"})
	deniedArchive := &recordingConfirmer{allow: false}
	res = tool.Run(Env{SessionID: "sess-3", Confirm: deniedArchive}, archiveArgs)
	if !res.IsError || !strings.Contains(res.Text, "未获用户确认") {
		t.Fatalf("a denied archive must be refused, got %q", res.Text)
	}
	if len(store.archived) != 0 {
		t.Fatalf("a denied archive must not touch the store, got %d", len(store.archived))
	}

	// The card must name the entry being deleted (its subject), not only its id.
	store.subjects = map[string]string{"mem-1": "产物目录"}
	allowedArchive := &recordingConfirmer{allow: true}
	res = tool.Run(Env{SessionID: "sess-3", Confirm: allowedArchive}, archiveArgs)
	if res.IsError {
		t.Fatalf("an allowed archive must succeed, got %q", res.Text)
	}
	if len(store.archived) != 1 || store.archived[0] != "mem-1" {
		t.Fatalf("an allowed archive must reach the store, got %v", store.archived)
	}
	if len(allowedArchive.calls) != 1 || !strings.Contains(allowedArchive.calls[0].detail, "产物目录") {
		t.Fatalf("the confirm card must name the memory's subject: %+v", allowedArchive.calls)
	}
}

// TestMemoryWrite_ListNeedsNoConfirmation pins that reading existing memories
// is not a change: it must not pop a confirm card.
func TestMemoryWrite_ListNeedsNoConfirmation(t *testing.T) {
	store := &fakeMemoryStore{listLines: []string{"mem-1 主题：测试命令"}}
	confirmer := &recordingConfirmer{allow: false}
	res := memoryTool(store).Run(Env{SessionID: "sess-3", Confirm: confirmer}, mustArgs(t, map[string]any{"action": "list"}))
	if res.IsError {
		t.Fatalf("list must succeed without confirmation, got %q", res.Text)
	}
	if len(confirmer.calls) != 0 {
		t.Fatalf("list is read-only and must not ask for confirmation: %+v", confirmer.calls)
	}
}
