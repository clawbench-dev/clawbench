package sharestore

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Share kinds used by the shared security/view helpers. File covers both a
// single file and a folder share.
const (
	ShareKindFile    = "file"
	ShareKindSession = "session"
	ShareKindMeeting = "meeting"
)

// ShareExpiryForDays returns the absolute expiry stored for a link created or
// updated with an explicit number of days. 0 means "never expires" (nil).
func ShareExpiryForDays(days int) any {
	if days <= 0 {
		return nil
	}
	return time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02 15:04:05")
}

// ValidShareTTLDays reports whether a caller-supplied expiry is in range.
func ValidShareTTLDays(days int) bool {
	return days >= 0 && days <= model.MaxShareLinkTTLDays
}

// FormatShareTime renders a stored share timestamp (bare UTC text or RFC3339)
// as an RFC3339 UTC instant, matching the other API timestamps.
func FormatShareTime(raw string) string {
	if raw == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return raw
}

// GetFileSharePasswordHash returns the stored password hash for an active file
// share token. ok=false means the token does not resolve (missing or expired).
func GetFileSharePasswordHash(token string) (hash string, ok bool, err error) {
	if token == "" {
		return "", false, nil
	}
	err = store.ReadDB().QueryRow(
		"SELECT password_hash FROM file_shares WHERE token = ? AND (expires_at IS NULL OR expires_at > datetime('now'))",
		token,
	).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("query file share password: %w", err)
	}
	return hash, true, nil
}

// GetFileShareSecurityByPath returns the active share's password hash and raw
// expiry for a file path, used to preserve them when a link is regenerated.
func GetFileShareSecurityByPath(path string) (passwordHash, expiresAt string, ok bool, err error) {
	if path == "" {
		return "", "", false, nil
	}
	err = store.ReadDB().QueryRow(
		"SELECT password_hash, COALESCE(expires_at, '') FROM file_shares WHERE path = ? AND (expires_at IS NULL OR expires_at > datetime('now'))",
		path,
	).Scan(&passwordHash, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("query file share security: %w", err)
	}
	return passwordHash, expiresAt, true, nil
}

// GetSessionShareSecurityBySession is the session-share counterpart of
// GetFileShareSecurityByPath.
func GetSessionShareSecurityBySession(sessionID string) (passwordHash, expiresAt string, ok bool, err error) {
	if sessionID == "" {
		return "", "", false, nil
	}
	err = store.ReadDB().QueryRow(
		"SELECT password_hash, COALESCE(expires_at, '') FROM session_shares WHERE session_id = ? AND (expires_at IS NULL OR expires_at > datetime('now'))",
		sessionID,
	).Scan(&passwordHash, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("query session share security: %w", err)
	}
	return passwordHash, expiresAt, true, nil
}

// GetSessionSharePasswordHash returns the stored password hash for an active
// session share token.
func GetSessionSharePasswordHash(token string) (hash string, ok bool, err error) {
	if token == "" {
		return "", false, nil
	}
	err = store.ReadDB().QueryRow(
		"SELECT password_hash FROM session_shares WHERE token = ? AND (expires_at IS NULL OR expires_at > datetime('now'))",
		token,
	).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("query session share password: %w", err)
	}
	return hash, true, nil
}

// GetLiveNoteSharePasswordHash returns the stored password hash for a meeting
// token (running or archived). Visibility (running room / published record) is
// decided by the caller.
func GetLiveNoteSharePasswordHash(token string) (hash string, ok bool, err error) {
	if token == "" || !store.ReadDBReady() {
		return "", false, nil
	}
	err = store.ReadDB().QueryRow(
		"SELECT share_password_hash FROM live_notes WHERE token = ?",
		token,
	).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("query live note share password: %w", err)
	}
	return hash, true, nil
}

// UpdateShareSecurity changes the access password and/or expiry of an existing
// share. passwordHash nil leaves the password untouched; "" clears it.
// expiresSet false leaves the expiry untouched; expiresAt nil means permanent.
// Returns ok=false when no row with that token exists.
func UpdateShareSecurity(kind, token string, passwordHash *string, expiresSet bool, expiresAt any) (bool, error) {
	if token == "" {
		return false, nil
	}
	var sets []string
	var args []any
	switch kind {
	case ShareKindFile, ShareKindSession:
		if passwordHash != nil {
			sets = append(sets, "password_hash = ?")
			args = append(args, *passwordHash)
		}
		if expiresSet {
			sets = append(sets, "expires_at = ?")
			args = append(args, expiresAt)
		}
	case ShareKindMeeting:
		if passwordHash != nil {
			sets = append(sets, "share_password_hash = ?")
			args = append(args, *passwordHash)
		}
		if expiresSet {
			sets = append(sets, "share_expires_at = ?", "share_expiry_explicit = 1")
			args = append(args, expiresAt)
		}
	default:
		return false, fmt.Errorf("unknown share kind %q", kind)
	}
	if len(sets) == 0 {
		return true, nil
	}
	table := map[string]string{
		ShareKindFile:    "file_shares",
		ShareKindSession: "session_shares",
		ShareKindMeeting: "live_notes",
	}[kind]
	query := "UPDATE " + table + " SET " + strings.Join(sets, ", ") + " WHERE token = ?"
	if kind == ShareKindMeeting {
		query += " AND hidden = 0"
	}
	args = append(args, token)
	res, err := store.WriteExec(query, args...)
	if err != nil {
		return false, fmt.Errorf("update %s share security: %w", kind, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ShareView is one recorded visit to a public share link.
type ShareView struct {
	ViewedAt  string `json:"viewedAt"`
	IP        string `json:"ip"`
	UserAgent string `json:"userAgent"`
}

// ShareViewSummary is the per-link visit summary shown on a share row.
type ShareViewSummary struct {
	Count        int    `json:"count"`
	LastViewedAt string `json:"lastViewedAt,omitempty"`
}

const (
	shareViewDedupeWindow = "-10 minutes"
	shareViewMaxPerToken  = 200
	shareViewMaxAge       = "-90 days"
)

// RecordShareView logs one public visit to a link.
//
// Repeat visits from the same IP within 10 minutes update the existing row
// instead of piling up rows on every refresh. The table is capped per link
// (200 newest rows) and by age (90 days) so it cannot grow without bound.
func RecordShareView(kind, token, ip, userAgent string) error {
	if token == "" || !store.ReadDBReady() {
		return nil
	}
	if len(ip) > 64 {
		ip = ip[:64]
	}
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	res, err := store.WriteExec(
		`UPDATE share_views SET viewed_at = CURRENT_TIMESTAMP, user_agent = ?
		  WHERE id = (
		        SELECT id FROM share_views
		         WHERE token = ? AND kind = ? AND ip = ?
		           AND viewed_at > datetime('now', ?)
		         ORDER BY id DESC LIMIT 1
		  )`,
		userAgent, token, kind, ip, shareViewDedupeWindow,
	)
	if err != nil {
		return fmt.Errorf("update share view: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := store.WriteExec(
			"INSERT INTO share_views (token, kind, ip, user_agent) VALUES (?, ?, ?, ?)",
			token, kind, ip, userAgent,
		); err != nil {
			return fmt.Errorf("insert share view: %w", err)
		}
	}
	if _, err := store.WriteExec(
		"DELETE FROM share_views WHERE token = ? AND kind = ? AND viewed_at < datetime('now', ?)",
		token, kind, shareViewMaxAge,
	); err != nil {
		return fmt.Errorf("prune old share views: %w", err)
	}
	if _, err := store.WriteExec(
		`DELETE FROM share_views
		  WHERE token = ? AND kind = ?
		    AND id NOT IN (
		          SELECT id FROM share_views
		           WHERE token = ? AND kind = ?
		           ORDER BY viewed_at DESC, id DESC LIMIT ?
		    )`,
		token, kind, token, kind, shareViewMaxPerToken,
	); err != nil {
		return fmt.Errorf("prune excess share views: %w", err)
	}
	return nil
}

// ListShareViews returns a link's recorded visits, newest first.
func ListShareViews(kind, token string) ([]ShareView, error) {
	views := make([]ShareView, 0)
	if token == "" {
		return views, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT viewed_at, ip, user_agent FROM share_views
		  WHERE token = ? AND kind = ?
		  ORDER BY viewed_at DESC, id DESC LIMIT ?`,
		token, kind, shareViewMaxPerToken,
	)
	if err != nil {
		return nil, fmt.Errorf("list share views: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var v ShareView
		if err := rows.Scan(&v.ViewedAt, &v.IP, &v.UserAgent); err != nil {
			return nil, fmt.Errorf("scan share view: %w", err)
		}
		v.ViewedAt = FormatShareTime(v.ViewedAt)
		views = append(views, v)
	}
	return views, rows.Err()
}

// ShareViewSummaries returns visit counts and last-visit times for the given
// tokens of one kind, keyed by token. Tokens with no visits are omitted.
func ShareViewSummaries(kind string, tokens []string) (map[string]ShareViewSummary, error) {
	out := make(map[string]ShareViewSummary)
	if len(tokens) == 0 {
		return out, nil
	}
	for start := 0; start < len(tokens); start += 500 {
		end := start + 500
		if end > len(tokens) {
			end = len(tokens)
		}
		chunk := tokens[start:end]
		if err := appendShareViewSummaries(kind, chunk, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// appendShareViewSummaries runs one chunked query and merges the results into out.
func appendShareViewSummaries(kind string, chunk []string, out map[string]ShareViewSummary) error {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
	args := make([]any, 0, len(chunk)+1)
	args = append(args, kind)
	for _, t := range chunk {
		args = append(args, t)
	}
	rows, err := store.ReadDB().Query(
		`SELECT token, COUNT(*), MAX(viewed_at) FROM share_views
		  WHERE kind = ? AND token IN (`+placeholders+`)
		  GROUP BY token`,
		args...,
	)
	if err != nil {
		return fmt.Errorf("share view summaries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var token, last string
		var count int
		if err := rows.Scan(&token, &count, &last); err != nil {
			return fmt.Errorf("scan share view summary: %w", err)
		}
		out[token] = ShareViewSummary{Count: count, LastViewedAt: FormatShareTime(last)}
	}
	return rows.Err()
}
