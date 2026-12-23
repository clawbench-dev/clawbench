package service

import (
	"encoding/json"
	"fmt"
	"testing"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// withOwnedTempDataDir runs the test against a fresh data directory and its own
// DB (moved here when card_decisions_test.go was retired).
//
// The pools are closed BEFORE the directory is removed: on Windows an open
// SQLite handle keeps ClawBench.db locked and t.TempDir's RemoveAll then fails
// the test with "The process cannot access the file". The original directory is
// re-opened afterwards so the shared pools do not stay pointed at a temp DB.
func withOwnedTempDataDir(t *testing.T) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		store.Close()
		model.DataDir = orig
		if orig != "" {
			_ = InitDB()
		}
	})
	if err := InitDB(); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
}

// The card id must be traceable to its message, because /api/cards/act checks
// that the message belongs to the session. A uuid prefix would turn that check
// into a no-op for every card.
func TestPostProcessBlocks_CardIDIsTraceableToMessage(t *testing.T) {
	withOwnedTempDataDir(t)
	setCardSpecsForTest(t)

	const sessionID = "sess-card-id"
	// 卡片内容是一个 cb-card 围栏块（见 internal/cardkit）。
	cardBlock := "```cb-card\n{\"card\":\"scheduled-task\",\"data\":{\"id\":42}}\n```"
	content, err := json.Marshal(map[string]any{
		"blocks": []model.ContentBlock{{Type: "text", Text: cardBlock}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var msgID int64
	if _, err := store.WriteExec(
		`INSERT INTO chat_history (project_id, role, content, backend, session_id) VALUES (0, 'assistant', ?, 'acp-mock', ?)`,
		string(content), sessionID,
	); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if err := store.ReadDB().QueryRow(
		`SELECT id FROM chat_history WHERE session_id = ? ORDER BY id DESC LIMIT 1`, sessionID,
	).Scan(&msgID); err != nil {
		t.Fatalf("read msg id: %v", err)
	}

	e := NewSessionExecutor(t.Context(), RunConfig{SessionID: sessionID, StreamingMessageID: msgID})
	got := e.postProcessBlocks([]model.ContentBlock{{Type: "text", Text: cardBlock}}, true)
	if len(got) != 1 || got[0].Type != "card" {
		t.Fatalf("blocks = %+v", got)
	}
	if want := fmt.Sprintf("card-%d-1", msgID); got[0].ID != want {
		t.Fatalf("card id = %q, want %q", got[0].ID, want)
	}
	// The ownership check looks the card block up in the session's messages:
	// persist the converted blocks the way the executor would.
	persisted, err := json.Marshal(map[string]any{"blocks": got})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteExec(`UPDATE chat_history SET content = ? WHERE id = ?`, string(persisted), msgID); err != nil {
		t.Fatalf("persist card block: %v", err)
	}
	if !cardsettle.CardBelongsToSession(sessionID, got[0].ID) {
		t.Fatalf("CardBelongsToSession rejected %q for %q", got[0].ID, sessionID)
	}
	if cardsettle.CardBelongsToSession("another-session", got[0].ID) {
		t.Fatal("the card must not belong to a different session")
	}
}

func setCardSpecsForTest(t *testing.T) {
	t.Helper()
	err := cardkit.Set([]cardkit.Spec{{
		Tag:         "scheduled-task",
		App:         "task-card",
		Title:       "任务",
		Fallback:    "已创建 #{{id}}",
		Attributes:  []cardkit.Attr{{Name: "id", Required: true, Type: cardkit.AttrNumber}},
		Prompt:      "emit it",
		PromptScope: "always",
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cardkit.ResetForTest)
}
