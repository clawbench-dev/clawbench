package selfimprove

import (
	"sync"
	"time"
)

// SourceSession is one session eligible for the nightly pass: a single-chat
// conversation that is archived (permanent) or soft-deleted (purged after the
// retention window). Both share chat_sessions.archived = 1; deleted_at tells
// them apart.
type SourceSession struct {
	ID        string
	ProjectID int64
	// InactiveAt is when the session stopped being live: deleted_at for a
	// soft-deleted session, updated_at (= archive time) for an archived one.
	// The pass now reads the NEWEST first: recently archived sessions are the
	// ones the user still has in mind.
	InactiveAt time.Time
	Deleted    bool
}

// SessionImprovement is one ledger row: the session was improved, and this
// many items (memory + skill) were proposed. OK=false means the pass failed and
// the session is retried next time; Error says why.
type SessionImprovement struct {
	SessionID     string
	ProjectID     int64
	Proposed      int
	LastMessageID int64
	OK            bool
	Error         string
	At            time.Time
}

// SourceSession is one session eligible for the nightly pass: a single-chat

// SourceMessage is one stored message, already reduced to what the analysis
// needs. Content is raw: plain text for user rows, the blocks JSON for
// assistant rows. Trimming happens in the runner so the truncation rules live
// in one place.
type SourceMessage struct {
	ID        int64
	Role      string
	Content   string
	AgentID   string
	CreatedAt time.Time
}

// SessionSource is the read-only window into stored conversations. It is an
// interface so the core package stays free of the database: the plugin
// implements it, tests use a fake.
type SessionSource interface {
	// ListPending returns sessions that still have work, NEWEST first (the
	// session archived most recently comes first), capped at limit.
	// projectID <= 0 means "every project".
	//
	// "has work" = never improved, or the last pass failed, or the session got
	// messages after the one recorded in the ledger. The ledger lives in the
	// database, so this is one query rather than a scan of per-session files.
	ListPending(projectID int64, limit int) ([]SourceSession, error)
	// Counts answers "how much is left, how much is done" for the panel's
	// progress line: Pending is the same set ListPending returns, uncapped
	// (a pass takes max_sessions_per_run a night; the backlog is what it is),
	// and Improved is how many sessions have a successful ledger row.
	Counts(projectID int64) (WorkCounts, error)
	// ReadMessages returns the session's messages in id order. A session that
	// vanished between listing and reading returns an empty slice, not an
	// error: being purged mid-pass is normal, not a failure.
	ReadMessages(sessionID string) ([]SourceMessage, error)
	// RecordImprovement writes the ledger row for one session: it was improved
	// (or failed, when OK is false) and this many items were proposed.
	RecordImprovement(rec SessionImprovement) error
}

// WorkCounts is the pair the panel shows as progress: what still needs a pass,
// and what has already been through one.
type WorkCounts struct {
	Pending  int `json:"pending"`
	Improved int `json:"improved"`
}

var (
	sourceMu      sync.RWMutex
	sessionSource SessionSource
)

// SetSessionSource installs the database-backed source. Called once by the
// plugin at startup; tests leave it nil and pass a fake directly.
func SetSessionSource(s SessionSource) {
	sourceMu.Lock()
	sessionSource = s
	sourceMu.Unlock()
}

// DefaultSource returns the installed source, or nil when the plugin has not
// wired one (the pass then does nothing rather than panicking).
func DefaultSource() SessionSource {
	sourceMu.RLock()
	defer sourceMu.RUnlock()
	return sessionSource
}

// projectPathForIDFn resolves a project id to its directory. Installed by the
// plugin at startup (the same pattern as skill.SetProjectIDResolver): the core
// package stays free of the database, and tests wire a fake or leave it nil.
//
// A nil resolver simply means "no project path available", which the caller
// treats as "no project description to read" — the review still runs, it just
// does not get the AGENTS.md context.
var (
	projectPathMu      sync.RWMutex
	projectPathForIDFn func(id int64) (string, bool)
)

// SetProjectPathResolver installs the project id → directory lookup.
func SetProjectPathResolver(fn func(id int64) (string, bool)) {
	projectPathMu.Lock()
	projectPathForIDFn = fn
	projectPathMu.Unlock()
}

// projectPathFor returns the directory of a project, or "" when the resolver
// is not installed, the id is unknown, or the lookup fails.
func projectPathFor(projectID int64) string {
	projectPathMu.RLock()
	fn := projectPathForIDFn
	projectPathMu.RUnlock()
	if fn == nil || projectID <= 0 {
		return ""
	}
	path, ok := fn(projectID)
	if !ok {
		return ""
	}
	return path
}
