package common

import (
	"log/slog"
)

// TargetStore is the one write the push backends need on the sticky target.
type TargetStore interface {
	GetLastSessionID(userID string) (string, error)
	SetLastSessionID(userID, sessionID string) error
}

// ReadStickyTarget returns the session a chat last addressed, or "" when none is
// recorded.
//
// A read failure is treated as "none recorded" rather than propagated: the
// caller answers with the "/ls" hint, which is the same thing the user needs
// either way, and a database hiccup must not break the reply path.
func ReadStickyTarget(channel string, db TargetStore, userID string) string {
	if db == nil {
		return ""
	}
	id, err := db.GetLastSessionID(userID)
	if err != nil {
		slog.Warn(channel+": read last session id failed", "error", err, "user_id", userID)
		return ""
	}
	return id
}

// WriteStickyTarget records the session a chat now addresses.
//
// A failure is logged but not surfaced: the message was already sent, and the
// user simply gets the "/ls" hint on their next unprefixed message.
func WriteStickyTarget(channel string, db TargetStore, userID, sessionID string) {
	if db == nil {
		return
	}
	if err := db.SetLastSessionID(userID, sessionID); err != nil {
		slog.Warn(channel+": record last session id failed", "error", err, "user_id", userID)
	}
}
