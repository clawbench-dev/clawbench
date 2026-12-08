package service_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	tagged := `{"blocks":[{"type":"text","text":"<clawbench-mention user=\"张三\"/>请看这个"}]}`
	assert.NotContains(t, service.ChatMessagePreview(tagged, true), "clawbench-mention")
	assert.Contains(t, service.ChatMessagePreview(tagged, false), "clawbench-mention")

	// The preview is capped at the index width, not the whole reply.
	long := strings.Repeat("长", 500)
	got := service.ChatMessagePreview(long, false)
	if n := len([]rune(got)); n > 201 {
		t.Fatalf("preview is %d runes, want it capped near 200", n)
	}
}

// --- card decisions ---------------------------------------------------------

const cardDecisionsDDL = `
CREATE TABLE IF NOT EXISTS card_decisions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	session_id TEXT NOT NULL,
	card_id TEXT NOT NULL,
	action TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	phase TEXT NOT NULL,
	data TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	notified_at DATETIME
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_card_decision_card ON card_decisions(session_id, card_id);
CREATE INDEX IF NOT EXISTS idx_card_decision_pending ON card_decisions(session_id, notified_at);`

func setupCardDecisions(t *testing.T) {
	t.Helper()
	db := setupDB(t)
	_, err := db.Exec(cardDecisionsDDL)
	require.NoError(t, err)
}

func TestRecordAndReadCardDecisions(t *testing.T) {
	setupCardDecisions(t)

	require.NoError(t, service.RecordCardDecision("s1", "card-a", "accept", "Proposal", "done",
		map[string]any{"reason": "looks good"}))
	require.NoError(t, service.RecordCardDecision("s1", "card-b", "dismiss", "", "done", nil))

	got, err := service.GetCardDecisions("s1")
	require.NoError(t, err)
	if len(got) != 2 {
		t.Fatalf("decisions = %+v, want 2", got)
	}
	if got["card-a"].Action != "accept" || got["card-a"].Title != "Proposal" {
		t.Fatalf("card-a = %+v", got["card-a"])
	}
	if got["card-a"].Data["reason"] != "looks good" {
		t.Fatalf("card-a data = %+v", got["card-a"].Data)
	}

	// A second action on the same card replaces the first.
	require.NoError(t, service.RecordCardDecision("s1", "card-a", "reject", "Proposal v2", "done", nil))
	got, err = service.GetCardDecisions("s1")
	require.NoError(t, err)
	if got["card-a"].Action != "reject" || got["card-a"].Title != "Proposal v2" {
		t.Fatalf("card-a after update = %+v", got["card-a"])
	}

	// Another session is not affected.
	other, err := service.GetCardDecisions("s2")
	require.NoError(t, err)
	if len(other) != 0 {
		t.Fatalf("s2 decisions = %+v, want none", other)
	}
}

func TestTakeCardNoticesReportsOncePerDecision(t *testing.T) {
	setupCardDecisions(t)

	require.NoError(t, service.RecordCardDecision("s1", "card-a", "accept", "Proposal", "done", nil))
	require.NoError(t, service.RecordCardDecision("s1", "card-b", "dismiss", "", "done", nil))

	notice := service.TakeCardNotices("s1")
	if !strings.Contains(notice, "accept") || !strings.Contains(notice, "dismiss") {
		t.Fatalf("notice = %q, want both actions", notice)
	}
	if !strings.Contains(notice, `"Proposal"`) {
		t.Fatalf("notice = %q, want the card title", notice)
	}

	// Delivered decisions are not repeated.
	if again := service.TakeCardNotices("s1"); again != "" {
		t.Fatalf("second notice = %q, want empty", again)
	}

	// A new action on an already-delivered card becomes pending again.
	require.NoError(t, service.RecordCardDecision("s1", "card-a", "reopen", "", "done", nil))
	if notice := service.TakeCardNotices("s1"); !strings.Contains(notice, "reopen") {
		t.Fatalf("notice after re-record = %q", notice)
	}

	// A session with nothing recorded has nothing to report.
	if got := service.TakeCardNotices("s2"); got != "" {
		t.Fatalf("empty session notice = %q", got)
	}
}
