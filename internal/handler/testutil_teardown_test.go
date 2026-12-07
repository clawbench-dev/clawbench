package handler

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// TestTurnLeakIsOurs pins the counter-only half of the timeout attribution rule:
// "the process-wide count is above the sample I took at setup".
//
// Both directions matter and they pull in opposite ways: attributing too much
// makes one stuck goroutine turn every later fixture red (the failure that
// prompted this), attributing too little silently swallows a genuine leak of the
// test that had it.
func TestTurnLeakIsOurs(t *testing.T) {
	cases := []struct {
		name     string
		inFlight int
		atSetup  int
		want     bool
	}{
		{"own goroutine still running", 1, 0, true},
		{"own goroutine on top of a pre-existing one", 2, 1, true},
		{"nothing in flight (caller should not have reached here)", 0, 0, false},
		{"carried over from an earlier test, unchanged", 1, 1, false},
		{"earlier test's leak partly finished", 1, 2, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := turnLeakIsOurs(tc.inFlight, tc.atSetup); got != tc.want {
				t.Fatalf("turnLeakIsOurs(%d, %d) = %v, want %v", tc.inFlight, tc.atSetup, got, tc.want)
			}
		})
	}
}

// TestTurnLeakAttribution pins the rule cancelEnvTurns actually reports with:
// the counter delta OR this fixture's own runner-registry / streaming-row
// signals.
//
// The case that made the second half necessary: an earlier test's leak exits
// while THIS fixture's own turn is still stuck, so the process-wide count is
// back at the setup sample. Reporting on the delta alone called that "not mine"
// and swallowed a real leak. streamingRow is fed from a real query on a real
// in-memory database, so the signal is the one production reads, not a literal.
func TestTurnLeakAttribution(t *testing.T) {
	cases := []struct {
		name            string
		inFlight        int
		atSetup         int
		ownRunning      []string
		streamingRow    bool
		wantOurs        bool
		wantCounterRose bool
	}{
		{
			name:     "carried over from an earlier test, this fixture clean",
			inFlight: 1, atSetup: 1,
			wantOurs: false, wantCounterRose: false,
		},
		{
			name:     "this fixture raised the count",
			inFlight: 2, atSetup: 1,
			wantOurs: true, wantCounterRose: true,
		},
		{
			name:     "earlier leak exited, this fixture's own row still streaming",
			inFlight: 1, atSetup: 1,
			streamingRow: true,
			wantOurs:     true, wantCounterRose: false,
		},
		{
			name:     "count level, this fixture's own session still running",
			inFlight: 1, atSetup: 1,
			ownRunning: []string{"session-of-this-fixture"},
			wantOurs:   true, wantCounterRose: false,
		},
		{
			name:         "count rose and this fixture's own signals are lit too",
			inFlight:     2,
			atSetup:      1,
			ownRunning:   []string{"session-of-this-fixture"},
			streamingRow: true,
			wantOurs:     true, wantCounterRose: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTeardownProbeDB(t, tc.streamingRow)

			// The signal is read back through the production query: if
			// hasStreamingRows ever stops seeing the row it claims to see, this
			// table would keep passing on a lie.
			if got := hasStreamingRows(t, db); got != tc.streamingRow {
				t.Fatalf("hasStreamingRows = %v, want %v", got, tc.streamingRow)
			}

			sig := turnLeakSignals{
				inFlight:           tc.inFlight,
				inFlightAtSetup:    tc.atSetup,
				ownSessionsRunning: tc.ownRunning,
				ownRowsStreaming:   tc.streamingRow,
			}
			if got := sig.ours(); got != tc.wantOurs {
				t.Fatalf("turnLeakSignals%+v.ours() = %v, want %v", sig, got, tc.wantOurs)
			}
			if got := sig.counterRose(); got != tc.wantCounterRose {
				t.Fatalf("turnLeakSignals%+v.counterRose() = %v, want %v (the two attributions must stay distinguishable, they print different messages)",
					sig, got, tc.wantCounterRose)
			}
		})
	}
}

// newTeardownProbeDB returns a private in-memory database with the minimum
// schema hasStreamingRows reads, optionally holding one still-streaming row.
func newTeardownProbeDB(t *testing.T, withStreamingRow bool) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open in-memory db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	if _, err = db.Exec(`CREATE TABLE chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		streaming INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatalf("create chat_history: %v", err)
	}
	if withStreamingRow {
		if _, err = db.Exec(`INSERT INTO chat_history (streaming) VALUES (1)`); err != nil {
			t.Fatalf("insert streaming row: %v", err)
		}
	}
	return db
}
