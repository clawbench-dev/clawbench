package selfimprove

import "time"

// SessionProgress is one session's outcome within a pass. It is handed to the
// ledger row and added to the pass totals; nothing is written to disk — the
// ledger table is what tells the next pass which sessions are already done.
type SessionProgress struct {
	SessionID     string
	ProjectID     int64
	LastMessageID int64
	OK            bool
	Error         string
	Processed     time.Time
	// Proposed is how many records the agent wrote (memory + skill).
	Proposed int
}
