package service

import "clawbench/internal/sessionsort"

// 实现在 internal/sessionsort，这里只为调用方零改动。
//
// 会话列表排序（排序模式、ORDER BY 键序列、keyset 游标谓词）是纯函数，
// 不碰会话运行时，按 archguard 规则 5 放在独立包；service 里只留转发。

// Session list ordering modes accepted from the list APIs (`sort=` query).
const (
	SessionSortRecent  = sessionsort.SessionSortRecent
	SessionSortCreated = sessionsort.SessionSortCreated
	SessionSortManual  = sessionsort.SessionSortManual
	SessionSortLegacy  = sessionsort.SessionSortLegacy
)

// SessionSortSpec is the ordering request for a paged session list.
type SessionSortSpec = sessionsort.SessionSortSpec

// sessionEmptyExpr is 1 when the session row `s` has never had a message.
const sessionEmptyExpr = sessionsort.SessionEmptyExpr

// sessionHideEmptyFilter is the WHERE fragment that drops message-less sessions.
const sessionHideEmptyFilter = sessionsort.SessionHideEmptyFilter

// NormalizeSessionSortMode maps an unknown / empty mode to recent.
func NormalizeSessionSortMode(mode string) string {
	return sessionsort.NormalizeSessionSortMode(mode)
}

// sessionListOrderBy renders the ORDER BY tail (without the keyword).
func sessionListOrderBy(spec SessionSortSpec, withManualOrder bool) string {
	return sessionsort.SessionListOrderBy(spec, withManualOrder)
}

// sessionListCursorPredicate renders the keyset predicate that selects rows
// strictly AFTER the cursor row, given the same key sequence the ORDER BY uses.
func sessionListCursorPredicate(spec SessionSortSpec, withManualOrder bool) (string, []any, bool) {
	return sessionsort.SessionListCursorPredicate(spec, withManualOrder)
}

// SessionCursorColumn returns the timestamp column ("created_at" /
// "updated_at") the list is ordered by — used to build the next page's cursor.
func SessionCursorColumn(spec SessionSortSpec) string {
	return sessionsort.SessionCursorColumn(spec)
}

// sessionOrderColumn is the timestamp that breaks ties among rows sharing the
// same (pinned, sort_order) — i.e. any row the user has never dragged.
func sessionOrderColumn() string {
	return sessionsort.OrderColumn()
}

func boolToInt(b bool) int {
	return sessionsort.BoolToInt(b)
}
