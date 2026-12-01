package service

import "testing"

// ClearBuiltinSummary is the primitive both rewrite paths use, so it is covered
// directly: it must drop the boundary, tolerate a session that never had one,
// and never write for an empty id.
func TestClearBuiltinSummary(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-clear"
	ids := seedHistoryWithIDs(t, session, [][2]string{{"user", "q1"}, {"assistant", "a1"}})
	SetBuiltinSummary(session, builtinSummary{
		Text:              "we did q1",
		UpToMessageID:     ids[1],
		CoversThroughTurn: 2,
	})
	if GetBuiltinSummary(session).Text == "" {
		t.Fatal("fixture did not store a summary")
	}

	ClearBuiltinSummary(session)
	if s := GetBuiltinSummary(session); s.Text != "" || s.UpToMessageID != 0 || s.CoversThroughTurn != 0 {
		t.Fatalf("summary survived ClearBuiltinSummary: %+v", s)
	}

	// Clearing again is a no-op, not an error (the WHERE clause matches nothing).
	ClearBuiltinSummary(session)
	// An empty id must not touch any row at all.
	ClearBuiltinSummary("")
}

// A summary that knows only its turn count (written before the id boundary
// existed) must still be invalidated when the cut leaves fewer turns than it
// claims: the position boundary is all it has, and it points into turns that
// no longer exist.
func TestInvalidateBuiltinSummaryAfterCut_LegacyTurnCountBoundary(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-legacy"
	ids := seedHistoryWithIDs(t, session, [][2]string{
		{"user", "q1"},
		{"assistant", "a1"},
		{"user", "q2"},
		{"assistant", "a2"},
	})
	// No UpToMessageID: only the declared turn count survives a migration.
	SetBuiltinSummary(session, builtinSummary{Text: "we did q1 and q2", CoversThroughTurn: 4})

	// Rewind to a1 leaves two turns (q1, a1); the summary claims four.
	invalidateBuiltinSummaryAfterCut(session, ids[1])
	if s := GetBuiltinSummary(session); s.Text != "" {
		t.Fatalf("a summary claiming more turns than remain must be dropped, got %+v", s)
	}
}

// The counterpart: a legacy summary that still fits the remaining history is
// kept, or every rewind would pay for a needless re-summarization.
func TestInvalidateBuiltinSummaryAfterCut_KeepsFittingLegacyBoundary(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-legacy-keep"
	ids := seedHistoryWithIDs(t, session, [][2]string{
		{"user", "q1"},
		{"assistant", "a1"},
		{"user", "q2"},
		{"assistant", "a2"},
	})
	SetBuiltinSummary(session, builtinSummary{Text: "we did q1", CoversThroughTurn: 2})

	// Rewind to a2 leaves all four turns, which still contain the two it covers.
	invalidateBuiltinSummaryAfterCut(session, ids[3])
	if s := GetBuiltinSummary(session); s.Text == "" {
		t.Fatal("a legacy summary that still fits must be kept")
	}
}

// No summary at all: the helper must return immediately instead of counting.
func TestInvalidateBuiltinSummaryAfterCut_NoSummary(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-none"
	ids := seedHistoryWithIDs(t, session, [][2]string{{"user", "q1"}, {"assistant", "a1"}})
	invalidateBuiltinSummaryAfterCut(session, ids[1])
	if s := GetBuiltinSummary(session); s.Text != "" {
		t.Fatalf("got a summary out of nowhere: %+v", s)
	}
}

// A summary with NEITHER boundary is kept: without a stated boundary there is
// no evidence it covers anything that was cut.
func TestInvalidateBuiltinSummaryAfterCut_KeepsBoundarylessSummary(t *testing.T) {
	setupRewindDB(t)
	const session = "rw-boundaryless"
	ids := seedHistoryWithIDs(t, session, [][2]string{{"user", "q1"}, {"assistant", "a1"}, {"user", "q2"}, {"assistant", "a2"}})
	SetBuiltinSummary(session, builtinSummary{Text: "something happened"})

	invalidateBuiltinSummaryAfterCut(session, ids[1])
	if s := GetBuiltinSummary(session); s.Text == "" {
		t.Fatal("a summary with no boundary makes no claim to invalidate")
	}
}
