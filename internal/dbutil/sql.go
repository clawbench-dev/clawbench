package dbutil

import "strings"

// Placeholders returns the bind-marker list for an IN (...) clause — "?,?,?"
// for n = 3. Returns "" for n <= 0, so a caller that concatenates it blindly
// still produces syntactically valid (if useless) SQL.
//
// It roughly ten packages needed this exact string and every one of them wrote
// its own copy; this is the one that service's 13 call sites were sharing from
// a live-notes file, moved here so a package that is being split out does not
// have to keep importing service for three lines.
func Placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
