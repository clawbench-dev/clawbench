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
	// The pass processes the oldest first, because a soft-deleted session may
	// be purged before an archived one.
	InactiveAt time.Time
	Deleted    bool
}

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
	// ListPending returns sessions that still have work, oldest inactive
	// first, capped at limit. projectID <= 0 means "every project".
	ListPending(projectID int64, limit int) ([]SourceSession, error)
	// ReadMessages returns the session's messages in id order. A session that
	// vanished between listing and reading returns an empty slice, not an
	// error: being purged mid-pass is normal, not a failure.
	ReadMessages(sessionID string) ([]SourceMessage, error)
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
