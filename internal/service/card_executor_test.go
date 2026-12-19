package service

import (
	"encoding/json"
	"fmt"
	"testing"

	"clawbench/internal/cardkit"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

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
	if !CardBelongsToSession(sessionID, got[0].ID) {
		t.Fatalf("CardBelongsToSession rejected %q for %q", got[0].ID, sessionID)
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
