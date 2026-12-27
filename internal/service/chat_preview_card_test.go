package service_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardsettle"
	"clawbench/internal/service"
)

// --- conversation index preview ---------------------------------------------

func TestChatMessagePreview(t *testing.T) {
	// Plain text is used as-is.
	assert.Equal(t, "", service.ChatMessagePreview("", false))
	assert.Equal(t, "plain answer", service.ChatMessagePreview("plain answer", false))

	// Block JSON keeps only the assistant's prose.
	blocks := `{"blocks":[{"type":"thinking","text":"internal"},{"type":"text","text":"the conclusion"}]}`
	assert.Equal(t, "the conclusion", service.ChatMessagePreview(blocks, false))

	// Group sessions run the same protocol-tag policy as the renderer, so a
	// routing tag never reaches the index; a single chat keeps the text as the
	// model wrote it (a reply discussing the syntax must not be truncated).
	taggedRaw, _ := json.Marshal(map[string]any{"blocks": []map[string]any{{"type": "text", "text": gm("请看这个", "张三")}}})
	tagged := string(taggedRaw)
	assert.NotContains(t, service.ChatMessagePreview(tagged, true), "group-mention")
	assert.Contains(t, service.ChatMessagePreview(tagged, false), "group-mention")

	// The preview is capped at the index width, not the whole reply.
	long := strings.Repeat("长", 500)
	got := service.ChatMessagePreview(long, false)
	if n := len([]rune(got)); n > 201 {
		t.Fatalf("preview is %d runes, want it capped near 200", n)
	}
}

// --- card settlements -------------------------------------------------------

const cardSettlementsDDL = `
CREATE TABLE IF NOT EXISTS card_settlements (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL,
	card_id TEXT NOT NULL,
	tag TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	state TEXT NOT NULL DEFAULT 'settled',
	verb TEXT NOT NULL DEFAULT '',
	answers TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	data TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	notified_at DATETIME
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_card_settlement_card ON card_settlements(session_id, card_id);
CREATE INDEX IF NOT EXISTS idx_card_settlement_pending ON card_settlements(session_id, notified_at);`

func setupCardSettlements(t *testing.T) {
	t.Helper()
	db := setupDB(t)
	_, err := db.Exec(cardSettlementsDDL)
	require.NoError(t, err)
}

func TestRecordAndReadCardActions(t *testing.T) {
	setupCardSettlements(t)

	require.NoError(t, cardsettle.RecordCardAction("s1", "card-a", "proposal", "Proposal", "dismiss",
		map[string]any{"reason": "looks good"}))
	require.NoError(t, cardsettle.RecordCardAction("s1", "card-b", "scheduled-task", "", "complete", nil))

	got, err := cardsettle.GetCardSettlements("s1")
	require.NoError(t, err)
	if len(got) != 2 {
		t.Fatalf("settlements = %+v, want 2", got)
	}
	if got["card-a"].Tag != "proposal" || got["card-a"].Verb != "dismiss" || got["card-a"].Title != "Proposal" {
		t.Fatalf("card-a = %+v", got["card-a"])
	}
	if got["card-a"].Data["reason"] != "looks good" {
		t.Fatalf("card-a data = %+v", got["card-a"].Data)
	}

	// A second action on the same card replaces the first.
	require.NoError(t, cardsettle.RecordCardAction("s1", "card-a", "proposal", "Proposal v2", "complete", nil))
	got, err = cardsettle.GetCardSettlements("s1")
	require.NoError(t, err)
	if got["card-a"].Verb != "complete" || got["card-a"].Title != "Proposal v2" {
		t.Fatalf("card-a after update = %+v", got["card-a"])
	}

	// Another session is not affected.
	other, err := cardsettle.GetCardSettlements("s2")
	require.NoError(t, err)
	if len(other) != 0 {
		t.Fatalf("s2 settlements = %+v, want none", other)
	}
}

func TestTakeCardNoticesReportsOncePerAction(t *testing.T) {
	setupCardSettlements(t)

	require.NoError(t, cardsettle.RecordCardAction("s1", "card-a", "proposal", "Proposal", "dismiss", nil))
	require.NoError(t, cardsettle.RecordCardAction("s1", "card-b", "scheduled-task", "", "complete", nil))

	notice := cardsettle.TakeCardNotices("s1")
	if !strings.Contains(notice, "proposal") || !strings.Contains(notice, "dismissed") {
		t.Fatalf("notice = %q, want the dismissed action", notice)
	}
	if !strings.Contains(notice, "scheduled-task") || !strings.Contains(notice, "completed") {
		t.Fatalf("notice = %q, want the completed action", notice)
	}
	if !strings.Contains(notice, `"Proposal"`) {
		t.Fatalf("notice = %q, want the card title", notice)
	}

	// Delivered settlements are not repeated.
	if again := cardsettle.TakeCardNotices("s1"); again != "" {
		t.Fatalf("second notice = %q, want empty", again)
	}

	// A new action on an already-delivered card becomes pending again.
	require.NoError(t, cardsettle.RecordCardAction("s1", "card-a", "proposal", "", "reopen", nil))
	if notice := cardsettle.TakeCardNotices("s1"); !strings.Contains(notice, "reopened") {
		t.Fatalf("notice after re-record = %q", notice)
	}

	// A session with nothing recorded has nothing to report.
	if got := cardsettle.TakeCardNotices("s2"); got != "" {
		t.Fatalf("empty session notice = %q", got)
	}
}
