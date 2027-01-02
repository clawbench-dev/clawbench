package sessionsort

import (
	"strconv"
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
// Mode "" (or an unknown value) falls back to recent. HideEmpty drops sessions
// that have never had a message: a freshly created placeholder is not shown at
// all. "Empty" is derived from chat_history (not a flag) so it cannot drift
// from what the user sees — a fork or a continued task copies messages, so it
// is NOT empty.
type SessionSortSpec struct {
	Mode      string
	HideEmpty bool
	// TagName, when non-empty, restricts the list to sessions carrying a tag of
	// that name visible in the caller's scope (project list: the project's own
	// or a global tag; global list: the session's own project's or global).
	TagName string
	// ProjectOrder (global list only, non-empty = grouped) is the FROZEN
	// project ranking of the paging session: the caller's project first, then
	// the other projects by their most recent session activity. The caller
	// computes it once for the first page (service.GlobalProjectOrder) and
	// echoes it back with the cursor, so a message sent while the user scrolls
	// cannot reshuffle the groups or skip a whole group. Inside each group the
	// usual (pinned, mode) order applies. Empty = the flat global list.
	ProjectOrder []int64
	// Keyset cursor of the last row of the previous page. A nil cursor key makes
	// the predicate incomplete and the caller falls back to the legacy
	// timestamp-only predicate.
	Cursor          string
	CursorID        string
	CursorPinned    *bool
	CursorSortOrder *int
	// CursorProjectID is the cursor row's project id (grouped list only); its
	// rank is looked up in ProjectOrder.
	CursorProjectID *int64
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
//
// 工作流运行会话（workflow / workflow_cron）是**壳**：它自己一条 chat_history
// 都不写（对话都在节点会话里），所以不能按「有没有消息」判空——否则一开
// 「隐藏空会话」整条运行就从列表里消失了。它永远不算空。
const SessionEmptyExpr = "(s.session_type NOT IN ('workflow', 'workflow_cron') AND NOT EXISTS (SELECT 1 FROM chat_history eh WHERE eh.session_id = s.id))"

// SessionHideEmptyFilter is the WHERE fragment applied when spec.HideEmpty is
// set: the complement of SessionEmptyExpr (sessions with at least one message).
const SessionHideEmptyFilter = " AND NOT " + SessionEmptyExpr

// maxProjectRank is the rank of a row whose project is not in the frozen
// order (a project that appeared mid-paging): it sorts after every listed one.
const maxProjectRank = 2147483647

// sortKeyKind identifies a key so the cursor predicate never has to match on
// SQL text.
type sortKeyKind int

const (
	keyPinned sortKeyKind = iota
	keySortOrder
	keyTimestamp
	keyID
	keyProjectRank
)

// sortKey is one column of the list's ORDER BY, with its cursor value.
type sortKey struct {
	kind sortKeyKind
	expr string
	desc bool
	val  any
}

// ProjectRankExpr renders the SQL expression giving a row its 0-based position
// in the frozen project order (maxProjectRank when its project is not listed).
// An explicit CASE per project rather than a string search: ids like 1 and 13
// would otherwise match each other's delimiter in a concatenated list.
func ProjectRankExpr(order []int64) string {
	var b strings.Builder
	b.WriteString("(CASE")
	for i, id := range order {
		b.WriteString(" WHEN s.project_id = ")
		b.WriteString(strconv.FormatInt(id, 10))
		b.WriteString(" THEN ")
		b.WriteString(strconv.Itoa(i))
	}
	b.WriteString(" ELSE ")
	b.WriteString(strconv.Itoa(maxProjectRank))
	b.WriteString(" END)")
	return b.String()
}

// projectRankOf returns the SAME value ProjectRankExpr yields for that project
// (0-based index in the frozen order, maxProjectRank when absent), so the
// cursor predicate and the ORDER BY key compare equal values.
func projectRankOf(order []int64, projectID int64) int {
	for i, id := range order {
		if id == projectID {
			return i
		}
	}
	return maxProjectRank
}

// SessionOrderKeys builds the ORDER BY key sequence. withManualOrder is false
// for the global list, which has no per-project drag order (manual falls back
// to recent activity there).
func SessionOrderKeys(spec SessionSortSpec, withManualOrder bool) []sortKey {
	var keys []sortKey
	// Grouped global list: the frozen project ranking leads, then the plain
	// (pinned, mode) order applies inside each project group.
	if !withManualOrder && len(spec.ProjectOrder) > 0 {
		keys = append(keys, sortKey{kind: keyProjectRank, expr: ProjectRankExpr(spec.ProjectOrder), desc: false})
	}
	keys = append(keys, sortKey{kind: keyPinned, expr: "s.pinned", desc: true})
	mode := spec.Mode
	if mode != SessionSortLegacy {
		mode = NormalizeSessionSortMode(mode)
	}
	switch mode {
	case SessionSortManual, SessionSortLegacy:
		if withManualOrder {
			keys = append(keys, sortKey{kind: keySortOrder, expr: "s.sort_order", desc: false})
		}
		if mode == SessionSortLegacy {
			keys = append(keys, sortKey{kind: keyTimestamp, expr: OrderColumn(), desc: true})
		} else {
			keys = append(keys, sortKey{kind: keyTimestamp, expr: colSessionUpdatedAt, desc: true})
		}
	case SessionSortCreated:
		keys = append(keys, sortKey{kind: keyTimestamp, expr: colSessionCreatedAt, desc: true})
	default:
		keys = append(keys, sortKey{kind: keyTimestamp, expr: colSessionUpdatedAt, desc: true})
	}
	keys = append(keys, sortKey{kind: keyID, expr: "s.id", desc: true})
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
		switch keys[i].kind {
		case keyProjectRank:
			if spec.CursorProjectID == nil {
				return "", nil, false
			}
			keys[i].val = projectRankOf(spec.ProjectOrder, *spec.CursorProjectID)
		case keyPinned:
			if spec.CursorPinned == nil {
				return "", nil, false
			}
			keys[i].val = BoolToInt(*spec.CursorPinned)
		case keySortOrder:
			if spec.CursorSortOrder == nil {
				return "", nil, false
			}
			keys[i].val = *spec.CursorSortOrder
		case keyTimestamp:
			if spec.Cursor == "" {
				return "", nil, false
			}
			keys[i].val = spec.Cursor
		case keyID:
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
