package sharestore

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// FileSharesDDL creates the file_shares table.
// Exported so handler tests and other external packages can create this table
// in their test databases.
//
// root is the directory the share is confined to. It is resolved once, at
// creation time (when the request is still authenticated), because the public
// read endpoints have no cookie and therefore cannot recompute the project
// boundary. An empty root means "legacy row" — readers fall back to the shared
// file's own directory (fail closed).

// ShareLinkExpiry returns the absolute expiry for a link created NOW, based on
// the current share.link_ttl_days setting. nil means "never expires".
//
// The value is stored on the row rather than recomputed at read time: changing
// the default must not retroactively kill (or extend) links that were handed
// out under the old rule.
func ShareLinkExpiry() any {
	days := model.ConfigInstance.Share.LinkTTLDays
	if days <= 0 {
		return nil
	}
	return time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02 15:04:05")
}

// GenerateShareToken returns a cryptographically random 32-hex-char token
// (128 bits of entropy), unguessable for capability-URL protection.
func GenerateShareToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate share token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// UpsertFileShare creates a new share for path (returns created=true) or, when a
// share already exists for path, rotates it to a fresh token (created=false).
// Rotating invalidates the previous link immediately — only the returned token
// is valid afterwards.
//
// root is the directory the public read endpoints confine this share to. The
// caller must supply it because only the (authenticated) creation request can
// determine the project boundary; see FileSharesDDL.
//
// projectPath is the project the share is created FROM (the active project
// cookie). It scopes the management list, so it must be captured here for the
// same reason root is: the list is project-scoped and a row left on the 0
// sentinel would be invisible in every project.
func UpsertFileShare(path, name, root, projectPath string) (token string, created bool, err error) {
	return UpsertFileShareWithSecurity(path, name, root, projectPath, "", ShareLinkExpiry())
}

// UpsertFileShareWithSecurity is UpsertFileShare with a caller-chosen access
// password hash and expiry. An empty passwordHash means no password; expiresAt
// nil means the link never expires.
func UpsertFileShareWithSecurity(path, name, root, projectPath, passwordHash string, expiresAt any) (token string, created bool, err error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return "", false, idErr
	}

	_, _, existing, getErr := GetFileShareByPath(path)
	if getErr != nil {
		return "", false, getErr
	}

	token, err = GenerateShareToken()
	if err != nil {
		return "", false, err
	}

	if existing {
		// Rotate: delete the old row first so the previous token stops working.
		if _, err := store.WriteExec("DELETE FROM file_shares WHERE path = ?", path); err != nil {
			return "", false, fmt.Errorf("delete stale share: %w", err)
		}
	}
	if _, err := store.WriteExec(
		"INSERT INTO file_shares (token, path, name, root, project_id, expires_at, password_hash) VALUES (?, ?, ?, ?, ?, ?, ?)",
		token, path, name, root, projectID, expiresAt, passwordHash,
	); err != nil {
		return "", false, fmt.Errorf("insert share: %w", err)
	}
	return token, !existing, nil
}

// GetFileShareByToken looks up a share by its capability token. Returns ok=false
// when no share matches (link is unknown or has been revoked). root is the
// stored confinement directory, or "" for rows created before the column
// existed (callers must then fail closed).
func GetFileShareByToken(token string) (path, name, root string, ok bool, err error) {
	if token == "" {
		return "", "", "", false, nil
	}
	row := store.ReadDB().QueryRow(
		"SELECT path, name, root FROM file_shares WHERE token = ? AND (expires_at IS NULL OR expires_at > datetime('now'))",
		token,
	)
	if err := row.Scan(&path, &name, &root); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", "", false, nil
		}
		return "", "", "", false, fmt.Errorf("query share by token: %w", err)
	}
	return path, name, root, true, nil
}

// GetFileShareProjectByToken returns the path of the project a share belongs to,
// so a revoke can confirm ownership before deleting. Returns ok=false when no
// such token exists. Mirrors GetSessionShareProjectByToken.
func GetFileShareProjectByToken(token string) (projectPath string, ok bool, err error) {
	if token == "" {
		return "", false, nil
	}
	row := store.ReadDB().QueryRow(
		`SELECT COALESCE(p.path, '')
		   FROM file_shares fs
		   LEFT JOIN projects p ON p.id = fs.project_id
		  WHERE fs.token = ?`,
		token,
	)
	if err := row.Scan(&projectPath); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("query file share project by token: %w", err)
	}
	return projectPath, true, nil
}

// GetFileShareByPath returns the active token (and stored name) for a file path.
// Returns ok=false when the file has no share.
func GetFileShareByPath(path string) (token, name string, ok bool, err error) {
	if path == "" {
		return "", "", false, nil
	}
	row := store.ReadDB().QueryRow(
		"SELECT token, name FROM file_shares WHERE path = ? AND (expires_at IS NULL OR expires_at > datetime('now'))",
		path,
	)
	if err := row.Scan(&token, &name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", false, nil
		}
		return "", "", false, fmt.Errorf("query share by path: %w", err)
	}
	return token, name, true, nil
}

// DeleteFileShareByToken revokes a single share link by token.
func DeleteFileShareByToken(token string) error {
	if token == "" {
		return nil
	}
	if _, err := store.WriteExec("DELETE FROM file_shares WHERE token = ?", token); err != nil {
		return fmt.Errorf("delete share by token: %w", err)
	}
	return nil
}

// DeleteFileShareByPath revokes the share for a single file path.
func DeleteFileShareByPath(path string) error {
	if path == "" {
		return nil
	}
	if _, err := store.WriteExec("DELETE FROM file_shares WHERE path = ?", path); err != nil {
		return fmt.Errorf("delete share by path: %w", err)
	}
	return nil
}

// DeleteFileSharesUnderPath revokes shares for the given path plus every file
// inside it (used when a directory is deleted or renamed away).
func DeleteFileSharesUnderPath(path string) error {
	if path == "" {
		return nil
	}
	// Child rows are matched with a LIKE prefix that accepts BOTH separator
	// styles: a stored share path may use '/' (production on Unix, or tests
	// written with forward-slash literals) or '\' (production on Windows).
	// Matching only one style silently fails to revoke shares on the other —
	// the LIKE runs under `ESCAPE '\'`, so each appended separator must be
	// escaped exactly like a separator appearing inside the path itself.
	prefix := escapeLikePrefix(path)
	if _, err := store.WriteExec(
		"DELETE FROM file_shares WHERE path = ? OR path LIKE ? ESCAPE '\\' OR path LIKE ? ESCAPE '\\'",
		path, prefix+"\\/%", prefix+"\\\\%",
	); err != nil {
		return fmt.Errorf("delete shares under path: %w", err)
	}
	return nil
}

// escapeLikePrefix escapes SQL LIKE wildcard characters so a literal path
// prefix can be matched safely (no partial-wildcard surprises).
func escapeLikePrefix(s string) string {
	r := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_")
	return r.Replace(s)
}

// DeleteFileShareByPaths revokes shares for multiple file paths in one statement.
func DeleteFileShareByPaths(paths []string) error {
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		if p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(clean)), ",")
	args := make([]any, 0, len(clean))
	for _, p := range clean {
		args = append(args, p)
	}
	if _, err := store.WriteExec("DELETE FROM file_shares WHERE path IN ("+placeholders+")", args...); err != nil {
		return fmt.Errorf("delete shares by paths: %w", err)
	}
	return nil
}

// DeleteAllFileShares revokes every share link of ONE project.
//
// Deliberately scoped, unlike a bare "DELETE FROM file_shares": the clear-all
// action is offered from a project's shared-files drawer, so revoking other
// projects' links would silently break their public URLs.
func DeleteAllFileShares(projectPath string) error {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	if _, err := store.WriteExec("DELETE FROM file_shares WHERE project_id = ?", projectID); err != nil {
		return fmt.Errorf("delete project file shares: %w", err)
	}
	return nil
}

// FileShare describes one active share link (list view item).
type FileShare struct {
	Token        string `json:"token"`
	Path         string `json:"path"` // absolute path of the shared file
	Name         string `json:"name"`
	CreatedAt    string `json:"createdAt"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	HasPassword  bool   `json:"hasPassword"`
	ViewCount    int    `json:"viewCount,omitempty"`
	LastViewedAt string `json:"lastViewedAt,omitempty"`
}

// ListFileShares returns the active shares created from projectPath, newest
// first. Scoped like ListSessionShares: a share path can name a private file, so
// listing every project's shares in every project would disclose both the
// existence and the absolute path of files the caller is not browsing.
//
// Returns an empty (non-nil) slice when there are no shares so JSON encodes as [].
func ListFileShares(projectPath string) ([]FileShare, error) {
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return nil, idErr
	}
	rows, err := store.ReadDB().Query(
		`SELECT token, path, name, created_at, COALESCE(expires_at, ''), password_hash != ''
		   FROM file_shares
		  WHERE project_id = ? AND (expires_at IS NULL OR expires_at > datetime('now'))
		  ORDER BY rowid DESC`,
		projectID,
	)
	if err != nil {
		return nil, fmt.Errorf("list file shares: %w", err)
	}
	defer func() { _ = rows.Close() }()

	shares := make([]FileShare, 0)
	for rows.Next() {
		var s FileShare
		if scanErr := rows.Scan(&s.Token, &s.Path, &s.Name, &s.CreatedAt, &s.ExpiresAt, &s.HasPassword); scanErr != nil {
			return nil, fmt.Errorf("scan file share: %w", scanErr)
		}
		s.ExpiresAt = FormatShareTime(s.ExpiresAt)
		shares = append(shares, s)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	tokens := make([]string, len(shares))
	for i := range shares {
		tokens[i] = shares[i].Token
	}
	views, err := ShareViewSummaries(ShareKindFile, tokens)
	if err != nil {
		return nil, err
	}
	for i := range shares {
		if v, ok := views[shares[i].Token]; ok {
			shares[i].ViewCount = v.Count
			shares[i].LastViewedAt = v.LastViewedAt
		}
	}
	return shares, nil
}
