package service

import (
	"encoding/json"
	"testing"

	"clawbench/internal/store"
)

// setupRewindDB is the builtin-history fixture plus the queue table that
// TruncateSessionAfterMessage deletes from in the same transaction.
func setupRewindDB(t *testing.T) {
	t.Helper()
	setupTestDBForBuiltinHistory(t)
	if _, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS queued_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL,
		project_id INTEGER NOT NULL,
		backend TEXT NOT NULL DEFAULT '',
		queue_id TEXT NOT NULL,
		content TEXT NOT NULL,
		files TEXT,
		source TEXT NOT NULL DEFAULT '',
		execution_id INTEGER NOT NULL DEFAULT 0,
		sort_order INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("create queued_messages: %v", err)
	}
	// ReplaceSessionHistory writes this column; the builtin fixture predates it.
	if _, err := store.WriteExec(
		`ALTER TABLE chat_history ADD COLUMN external_message_id TEXT NOT NULL DEFAULT ''`,
	); err != nil {
		t.Fatalf("add external_message_id: %v", err)
	}
}

// TestRewind_DropsSummaryThatCoveredTheDiscardedTurns pins the mirror image of
// the "claims work it never did" defect: after a rewind, a summary that stood
// for the discarded turns must not survive. Kept, it made the next turn replay
// ONLY the summary — describing work the user had just thrown away — while
// suppressing the turns that did survive.
func TestRewind_DropsSummaryThatCoveredTheDiscardedTurns(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-stale"

	ids := seedHistoryWithIDs(t, session, [][2]string{
		{"user", "q1"},
		{"assistant", "a1"},
		{"user", "q2"},
		{"assistant", "a2"},
		{"user", "q3"},
		{"assistant", "a3"},
	})
	// Compaction folded everything up to a2.
	SetBuiltinSummary(session, builtinSummary{
		Text:              "we did q1 and q2",
		UpToMessageID:     ids[3],
		CoversThroughTurn: 4,
	})

	// Rewind to a1: q2/a2/q3/a3 are discarded.
	if _, err := TruncateSessionAfterMessage(session, ids[1]); err != nil {
		t.Fatalf("rewind: %v", err)
	}

	if s := GetBuiltinSummary(session); s.Text != "" {
		t.Fatalf("a summary covering the discarded turns must be dropped, got %+v", s)
	}
	got := buildBuiltinHistory(session, 0, GetBuiltinSummary(session))
	if len(got) != 2 {
		t.Fatalf("the surviving turns must be replayed verbatim, got %d: %+v", len(got), got)
	}
	// A user turn carries its body in Text; an assistant turn carries it in
	// Segments, so the answer's text is asserted where it actually lives.
	if got[0].Text != "q1" || len(got[1].Segments) != 1 || got[1].Segments[0].Text != "a1" {
		t.Fatalf("wrong surviving turns: %+v", got)
	}
}

// TestRewind_KeepsSummaryThatStillDescribesTheRemainingTurns is the other side:
// a boundary that lands at or before the anchor still describes history that
// exists, so dropping it would cost a needless re-summarization.
func TestRewind_KeepsSummaryThatStillDescribesTheRemainingTurns(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-keep"

	ids := seedHistoryWithIDs(t, session, [][2]string{
		{"user", "q1"},
		{"assistant", "a1"},
		{"user", "q2"},
		{"assistant", "a2"},
		{"user", "q3"},
		{"assistant", "a3"},
	})
	// Compaction folded only q1/a1.
	SetBuiltinSummary(session, builtinSummary{
		Text:              "we did q1",
		UpToMessageID:     ids[1],
		CoversThroughTurn: 2,
	})

	// Rewind to a2: only q3/a3 are discarded.
	if _, err := TruncateSessionAfterMessage(session, ids[3]); err != nil {
		t.Fatalf("rewind: %v", err)
	}

	if s := GetBuiltinSummary(session); s.Text == "" {
		t.Fatal("a summary that still describes surviving history must be kept")
	}
	got := buildBuiltinHistory(session, 0, GetBuiltinSummary(session))
	if len(got) != 2 || got[0].Text != "q2" || len(got[1].Segments) != 1 || got[1].Segments[0].Text != "a2" {
		t.Fatalf("only the turns after the boundary must replay, got %+v", got)
	}
}

// TestReplaceSessionHistory_DropsTheCompactionSummary pins the same invalidation
// on the other rewrite path: a replayed transcript replaces the whole
// conversation, so a boundary measured on the OLD rows would suppress turns of
// the new history by position.
func TestReplaceSessionHistory_DropsTheCompactionSummary(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-replace"

	seedHistoryWithIDs(t, session, [][2]string{
		{"user", "old question"}, {"assistant", "old answer"},
	})
	SetBuiltinSummary(session, builtinSummary{
		Text:              "we did the old work",
		UpToMessageID:     2,
		CoversThroughTurn: 2,
	})

	content, _ := json.Marshal(map[string]any{
		"blocks": []map[string]any{{"type": "text", "text": "imported question"}},
	})
	if _, err := ReplaceSessionHistory(session, "/tmp/p", "builtin", []ReplayMessage{
		{Role: roleUser, Content: string(content), ExtMsgID: "m1"},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	if s := GetBuiltinSummary(session); s.Text != "" {
		t.Fatalf("a summary of the replaced transcript must be dropped, got %+v", s)
	}
	if got := buildBuiltinHistory(session, 0, GetBuiltinSummary(session)); len(got) != 1 {
		t.Fatalf("the imported turn must be replayed, got %d: %+v", len(got), got)
	}
}
