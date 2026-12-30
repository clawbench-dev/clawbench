package sessionsort

import (
	"strings"

	"clawbench/internal/model"
)

// Session list ordering modes accepted from the list APIs (`sort=` query).
const (
	// SessionSortRecent: most recent activity first (updated_at DESC).
	SessionSortRecent = "recent"
	// SessionSortCreated: newest created first (created_at DESC).
	SessionSortCreated = "created"
	// SessionSortManual: the user's drag order (sort_order ASC), then activity.
	SessionSortManual = "manual"
	// SessionSortLegacy is the pre-menu behavior: the drag order leads, then
	// the timestamp column the chat.session_sort_recent switch selects.
	SessionSortLegacy = ""
)

// SQL column expressions shared by the ORDER BY keys and the keyset cursor
// predicate; keeping them in one place stops the two from drifting apart.
const (
	colSessionCreatedAt = "s.created_at"
	colSessionUpdatedAt = "s.updated_at"
)

// SessionSortSpec is the ordering request for a paged session list.
//
// Mode "" (or an unknown value) falls back to recent. EmptyLast pushes sessions
// that have never had a message to the bottom of the list: a freshly created
// placeholder must not sit above conversations the user actually had. "Empty"
// is derived from chat_history (not a flag) so it cannot drift from what the
// user sees — a fork or a continued task copies messages, so it is NOT empty.
type SessionSortSpec struct {
	Mode      string
	EmptyLast bool
	// TagName, when non-empty, restricts the list to sessions carrying a tag of
	// that name visible in the caller's scope (project list: the project's own
	// or a global tag; global list: the session's own project's or global).
	TagName string
	// Keyset cursor of the last row of the previous page. CursorEmpty is nil
	// for a first page; a nil cursor key makes the predicate incomplete and the
	// caller falls back to the legacy timestamp-only predicate.
	Cursor          string
	CursorID        string
	CursorPinned    *bool
	CursorSortOrder *int
	CursorEmpty     *bool
}

// NormalizeSessionSortMode maps an unknown / empty mode to recent.
func NormalizeSessionSortMode(mode string) string {
	switch mode {
	case SessionSortCreated, SessionSortManual:
		return mode
	default:
		return SessionSortRecent
	}
}

// SessionEmptyExpr is 1 when the session row `s` has never had a message.
//
// "Empty" is derived from chat_history rather than a column on chat_sessions:
// every way a session can get content (send, group speech, fork copy, task
// continue, workflow node turn) writes chat_history, so the predicate cannot
// drift from what the user sees. It probes idx_history_session_id.
const SessionEmptyExpr = "(NOT EXISTS (SELECT 1 FROM chat_history eh WHERE eh.session_id = s.id))"

// sortKey is one column of the list's ORDER BY, with its cursor value.
type sortKey struct {
	expr string
	desc bool
	val  any
}

// SessionOrderKeys builds the ORDER BY key sequence. withManualOrder is false
// for the global list, which has no per-project drag order (manual falls back
// to recent activity there).
func SessionOrderKeys(spec SessionSortSpec, withManualOrder bool) []sortKey {
	keys := []sortKey{{expr: "s.pinned", desc: true}}
	if spec.EmptyLast {
		keys = append(keys, sortKey{expr: SessionEmptyExpr, desc: false})
	}
	mode := spec.Mode
	if mode != SessionSortLegacy {
		mode = NormalizeSessionSortMode(mode)
	}
	switch mode {
	case SessionSortManual, SessionSortLegacy:
		if withManualOrder {
			keys = append(keys, sortKey{expr: "s.sort_order", desc: false})
		}
		if mode == SessionSortLegacy {
			keys = append(keys, sortKey{expr: OrderColumn(), desc: true})
		} else {
			keys = append(keys, sortKey{expr: colSessionUpdatedAt, desc: true})
		}
	case SessionSortCreated:
		keys = append(keys, sortKey{expr: colSessionCreatedAt, desc: true})
	default:
		keys = append(keys, sortKey{expr: colSessionUpdatedAt, desc: true})
	}
	keys = append(keys, sortKey{expr: "s.id", desc: true})
	return keys
}

// SessionListOrderBy renders the ORDER BY tail (without the keyword).
func SessionListOrderBy(spec SessionSortSpec, withManualOrder bool) string {
	keys := SessionOrderKeys(spec, withManualOrder)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		dir := "ASC"
		if k.desc {
			dir = "DESC"
		}
		parts = append(parts, k.expr+" "+dir)
	}
	return strings.Join(parts, ", ")
}

// SessionListCursorPredicate renders the keyset predicate that selects rows
// strictly AFTER the cursor row, given the same key sequence the ORDER BY uses.
//
// Returns ok=false when the cursor is incomplete (any key value missing), in
// which case the caller keeps its legacy timestamp-only predicate.
func SessionListCursorPredicate(spec SessionSortSpec, withManualOrder bool) (string, []any, bool) {
	keys := SessionOrderKeys(spec, withManualOrder)
	for i := range keys {
		switch keys[i].expr {
		case "s.pinned":
			if spec.CursorPinned == nil {
				return "", nil, false
			}
			keys[i].val = BoolToInt(*spec.CursorPinned)
		case SessionEmptyExpr:
			if spec.CursorEmpty == nil {
				return "", nil, false
			}
			keys[i].val = BoolToInt(*spec.CursorEmpty)
		case "s.sort_order":
			if spec.CursorSortOrder == nil {
				return "", nil, false
			}
			keys[i].val = *spec.CursorSortOrder
		case colSessionCreatedAt, colSessionUpdatedAt:
			if spec.Cursor == "" {
				return "", nil, false
			}
			keys[i].val = spec.Cursor
		case "s.id":
			if spec.CursorID == "" {
				return "", nil, false
			}
			keys[i].val = spec.CursorID
		}
	}

	// Build from the innermost key outwards:
	//   k0 < v0 OR (k0 = v0 AND (k1 < v1 OR (k1 = v1 AND ...)))
	// where `<` is `>` for an ascending key.
	var cond string
	var args []any
	for i := len(keys) - 1; i >= 0; i-- {
		k := keys[i]
		op := "<"
		if !k.desc {
			op = ">"
		}
		term := k.expr + " " + op + " ?"
		a := []any{k.val}
		if cond != "" {
			term = "(" + term + " OR (" + k.expr + " = ? AND " + cond + "))"
			a = append(a, k.val)
			a = append(a, args...)
		}
		cond = term
		args = a
	}
	return "(" + cond + ")", args, true
}

// SessionCursorColumn returns the timestamp column ("created_at" /
// "updated_at") the list is ordered by — used to build the next page's cursor.
func SessionCursorColumn(spec SessionSortSpec) string {
	switch spec.Mode {
	case SessionSortLegacy:
		if model.ChatSessionSortRecent {
			return "updated_at"
		}
		return "created_at"
	case SessionSortCreated:
		return "created_at"
	default:
		return "updated_at"
	}
}

// OrderColumn is the timestamp column ("created_at" / "updated_at") that
// breaks ties among rows sharing the same (pinned, sort_order), i.e. any row
// the user has never dragged. The alias prefix is required: every caller
// queries the session table as `s` (including the ROW_NUMBER in
// ReorderSessions).
//
// Legacy default: created_at DESC (creation order, stable: a session never
// moves on its own) unless chat.session_sort_recent is on, in which case
// updated_at DESC. The list APIs take an explicit SessionSortSpec; this stays
// for ReorderSessions, which numbers unposted rows in the same order the list
// shows them.
func OrderColumn() string {
	if model.ChatSessionSortRecent {
		return colSessionUpdatedAt
	}
	return colSessionCreatedAt
}

// BoolToInt maps a bool to the 0/1 integer SQLite stores for a flag column.
func BoolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
