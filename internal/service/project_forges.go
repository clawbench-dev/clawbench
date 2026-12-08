package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"clawbench/internal/store"

	"clawbench/internal/forge"
)

// ProjectForgesDDL creates the project_forges table and its indexes.
// Exported so handler tests and other external packages can create this table
// in their test databases, keeping one source of truth for the schema.
const ProjectForgesDDL = `
CREATE TABLE IF NOT EXISTS project_forges (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL,
	platform   TEXT NOT NULL,
	host       TEXT NOT NULL,
	scheme     TEXT NOT NULL DEFAULT '',
	owner      TEXT NOT NULL,
	repo       TEXT NOT NULL,
	source     TEXT NOT NULL DEFAULT 'auto',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_project_forges_path ON project_forges(project_id);
CREATE INDEX IF NOT EXISTS idx_project_forges_repo ON project_forges(platform, host, owner, repo);
`

// ProjectForge is a persisted binding between a ClawBench project and a remote
// repository.
type ProjectForge struct {
	ID          int64  `json:"id"`
	ProjectPath string `json:"projectPath"`
	Platform    string `json:"platform"`
	Host        string `json:"host"`
	// Scheme is the API scheme ("http" or "https") this binding's host is
	// reached with, or "" when the remote did not say (an ssh or scp remote).
	// It is NOT part of the binding's identity: Host remains the key for
	// credentials, snapshots, rate limits and read state, so the same instance
	// over http and https stays one repository. See forge.ResolveScheme for how
	// "" is resolved at request time.
	Scheme string `json:"scheme,omitempty"`
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	// Source is "auto" (derived from the git remote) or "manual" (set by the
	// user to override the remote).
	Source    string `json:"source"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// Slug returns the canonical owner/repo identifier.
func (p ProjectForge) Slug() string { return p.Owner + "/" + p.Repo }

// RepoKey returns the binding's repository identity.
//
// Read state is stored per REPOSITORY, not per project: one upstream item is one
// item, even when two projects happen to be bound to the same repo. Keeping the
// conversion here means every caller derives the key the same way.
func (p ProjectForge) RepoKey() ForgeRepoKey {
	return ForgeRepoKey{Platform: p.Platform, Host: p.Host, Owner: p.Owner, Repo: p.Repo}
}

// GetProjectForge returns the binding for a project, or (nil, nil) when none
// exists.
func GetProjectForge(projectPath string) (*ProjectForge, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	projectID, _, idErr := store.ProjectIDByPath(projectPath)
	if idErr != nil {
		return nil, idErr
	}
	if !store.ProjectID2Valid(projectID) {
		return nil, nil
	}
	row := store.ReadDB().QueryRow(
		`SELECT f.id, COALESCE(p.path, ''), f.platform, f.host, f.scheme, f.owner, f.repo, f.source, f.created_at, f.updated_at
		   FROM project_forges f
		   LEFT JOIN projects p ON p.id = f.project_id
		  WHERE f.project_id = ?`,
		projectID,
	)
	return scanProjectForge(row)
}

// scanProjectForge reads a single row, returning (nil, nil) on no rows.
func scanProjectForge(row interface {
	Scan(dest ...any) error
},
) (*ProjectForge, error) {
	var pf ProjectForge
	err := row.Scan(&pf.ID, &pf.ProjectPath, &pf.Platform, &pf.Host, &pf.Scheme, &pf.Owner, &pf.Repo, &pf.Source, &pf.CreatedAt, &pf.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pf, nil
}

// UpsertProjectForge creates or replaces the binding for a project. The
// project_path is normalized first. platform/host/owner/repo must be non-empty.
func UpsertProjectForge(pf ProjectForge) error {
	if !store.DBReady() {
		return nil
	}
	if store.NormalizeProjectPath(pf.ProjectPath) == "" {
		return fmt.Errorf("project_forges: project path is required")
	}
	if pf.Platform == "" || pf.Host == "" || pf.Owner == "" || pf.Repo == "" {
		return fmt.Errorf("project_forges: platform, host, owner and repo are required")
	}
	projectID, idErr := store.ProjectIDForPath(pf.ProjectPath)
	if idErr != nil {
		return idErr
	}
	source := pf.Source
	if source == "" {
		source = LiveNoteShotReasonManual
	}
	_, err := store.WriteExec(
		`INSERT INTO project_forges (project_id, platform, host, scheme, owner, repo, source)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(project_id) DO UPDATE SET
			platform = excluded.platform,
			host = excluded.host,
			scheme = excluded.scheme,
			owner = excluded.owner,
			repo = excluded.repo,
			source = excluded.source,
			updated_at = CURRENT_TIMESTAMP`,
		projectID, pf.Platform, pf.Host, pf.Scheme, pf.Owner, pf.Repo, source,
	)
	if err != nil {
		slog.Warn("project_forges: upsert failed", "error", err, "project_id", projectID)
	}
	return err
}

// ClearAllProjectForges removes every project's forge binding.
//
// This is what turning the integration off means: the user asked to stop using
// GitHub/GitLab, so the bindings go away rather than being silently kept and
// revived on the next enable. Bindings are also what drives polling, so an
// empty table means the poller has nothing to fetch.
//
// Projects that HAD a binding are marked forge_bind_opt_out so the next
// GET /api/forge/binding cannot auto-bind the same repository straight back
// from the git remote. That is what makes "re-enabling does not restore these
// links" true rather than a promise the code breaks on the first panel visit —
// and it matches what a manual unbind does.
//
// Projects that were never bound are deliberately NOT marked: the flag records
// a decision about a specific project, and stamping it everywhere would make
// re-enabling behave differently from a fresh install for projects the user
// never touched.
//
// Both statements run in one transaction: a partial clear would leave some
// projects bound while polling is already disabled.
//
// Returns the number of bindings removed.
func ClearAllProjectForges() (int64, error) {
	if !store.DBReady() {
		return 0, nil
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return 0, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	// Collect the affected projects BEFORE deleting: afterwards there is nothing
	// left to derive the set from.
	projectIDs, collectErr := collectProjectIDs(tx)
	if collectErr != nil {
		return 0, collectErr
	}

	res, err := tx.ExecContext(context.Background(), "DELETE FROM project_forges")
	if err != nil {
		return 0, err
	}
	removed, _ := res.RowsAffected()

	for _, id := range projectIDs {
		if _, execErr := tx.ExecContext(
			context.Background(),
			`UPDATE projects SET forge_bind_opt_out = 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			id,
		); execErr != nil {
			return 0, execErr
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return removed, nil
}

// collectProjectIDs returns the distinct project ids currently holding a forge
// binding. Extracted from ClearAllProjectForges to keep that function's
// complexity in check and to make the row-walking teardown obvious: the
// deferred Close runs on every return path, including scan and iteration
// errors.
func collectProjectIDs(tx *sql.Tx) ([]int64, error) {
	rows, err := tx.QueryContext(context.Background(), `SELECT DISTINCT project_id FROM project_forges`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var projectIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		projectIDs = append(projectIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return projectIDs, nil
}

// DeleteProjectForge removes a project's binding.
func DeleteProjectForge(projectPath string) error {
	if !store.DBReady() {
		return nil
	}
	projectID, ok, idErr := store.ProjectIDByPath(projectPath)
	if idErr != nil {
		return idErr
	}
	if !ok || !store.ProjectID2Valid(projectID) {
		return nil
	}
	_, err := store.WriteExec("DELETE FROM project_forges WHERE project_id = ?", projectID)
	return err
}

// AutoBindProjectForge binds a project to a remote derived from its git remote,
// unless the user has explicitly opted out (by unbinding) or a binding already
// exists.
//
// This is a single atomic statement on purpose. The obvious read-then-write
// (GetProjectForge → UpsertProjectForge) has two races: an in-flight GET that
// already read "unbound" could write back *after* the user's DELETE commits
// (resurrecting the binding), and two concurrent GETs — the app fetches the
// binding on mount and the panel fetches it again when opened — would both
// write. ON CONFLICT DO NOTHING also guarantees a user's manual binding is
// never overwritten by a later auto-bind.
//
// Returns true when this call created the binding.
func AutoBindProjectForge(projectPath string, remote forge.Remote) (bool, error) {
	if !store.DBReady() {
		return false, nil
	}
	if store.NormalizeProjectPath(projectPath) == "" {
		return false, nil
	}
	if remote.Platform == "" || remote.Host == "" || remote.Owner == "" || remote.Repo == "" {
		return false, fmt.Errorf("project_forges: platform, host, owner and repo are required")
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return false, idErr
	}
	res, err := store.WriteExec(
		`INSERT INTO project_forges (project_id, platform, host, scheme, owner, repo, source)
		 SELECT ?, ?, ?, ?, ?, ?, 'auto'
		 WHERE NOT EXISTS (
			SELECT 1 FROM projects
			WHERE id = ? AND forge_bind_opt_out = 1
		 )
		 ON CONFLICT(project_id) DO NOTHING`,
		projectID, string(remote.Platform), remote.Host, remote.Scheme, remote.Owner, remote.Repo, projectID,
	)
	if err != nil {
		slog.Warn("project_forges: auto-bind failed", "error", err, "project_id", projectID)
		return false, err
	}
	// The count is advisory (did this call create the row?). The statement itself
	// already succeeded, so a driver that cannot report the count is not an error.
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetForgeBindOptOut records whether the user has explicitly unbound this
// project's forge repository.
//
// While set, AutoBindProjectForge leaves the project unbound. This is what stops
// "unbind" from being undone by the next GET. It is intentionally not scoped to
// a particular remote: the user said they do not want a binding, so changing the
// git remote afterwards does not re-enable auto-binding. An explicit POST
// binding clears it.
func SetForgeBindOptOut(projectPath string, optedOut bool) error {
	if !store.DBReady() {
		return nil
	}
	if store.NormalizeProjectPath(projectPath) == "" {
		return nil
	}
	v := 0
	if optedOut {
		v = 1
	}
	projectID, idErr := store.ProjectIDForPath(projectPath)
	if idErr != nil {
		return idErr
	}
	// project_meta was folded into projects; the flag is now a column there.
	_, err := store.WriteExec(
		`UPDATE projects SET forge_bind_opt_out = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		v, projectID,
	)
	return err
}

// IsForgeBindOptedOut reports whether the user has explicitly unbound this
// project. A missing row means "not opted out".
func IsForgeBindOptedOut(projectPath string) (bool, error) {
	if !store.ReadDBReady() {
		return false, nil
	}
	projectID, _, idErr := store.ProjectIDByPath(projectPath)
	if idErr != nil {
		return false, idErr
	}
	if !store.ProjectID2Valid(projectID) {
		return false, nil
	}
	var v int
	err := store.ReadDB().QueryRow(
		`SELECT forge_bind_opt_out FROM projects WHERE id = ?`, projectID,
	).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return v == 1, nil
}

// ListProjectForges returns all bindings, newest first.
func ListProjectForges() ([]ProjectForge, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT f.id, COALESCE(p.path, ''), f.platform, f.host, f.scheme, f.owner, f.repo, f.source, f.created_at, f.updated_at
		   FROM project_forges f
		   LEFT JOIN projects p ON p.id = f.project_id
		  ORDER BY f.updated_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ProjectForge
	for rows.Next() {
		var pf ProjectForge
		if err := rows.Scan(&pf.ID, &pf.ProjectPath, &pf.Platform, &pf.Host, &pf.Scheme, &pf.Owner, &pf.Repo, &pf.Source, &pf.CreatedAt, &pf.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, pf)
	}
	return out, rows.Err()
}

// UniqueForgeRepos returns the distinct (platform, host, owner, repo) tuples
// across all bindings. Polling is keyed by repo, not by project row, so the
// same repository bound to two projects is fetched once.
func UniqueForgeRepos() ([]ForgeRepoRef, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(
		`SELECT DISTINCT platform, host, owner, repo FROM project_forges`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ForgeRepoRef
	for rows.Next() {
		var r ForgeRepoRef
		if err := rows.Scan(&r.Platform, &r.Host, &r.Owner, &r.Repo); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ForgeRepoRef identifies a repository independently of any project binding.
type ForgeRepoRef struct {
	Platform string
	Host     string
	Owner    string
	Repo     string
	// ProjectPath is the project binding this sync was triggered for. It is
	// NOT part of the repository's identity (Key ignores it): the same repo
	// bound by two projects is one polled unit, and only one of those bindings
	// is carried here — the most recently updated one, since ListProjectForges
	// orders by updated_at DESC and the poller keeps the first row per repo.
	//
	// It exists purely so a notification can navigate to a project that
	// actually has this repository bound. The unread badge and the forge panel
	// are project-scoped, so a notification without it would send the user to
	// whichever project happens to be active, where the row does not exist.
	ProjectPath string
}

// Key returns a stable identity string for the repository.
//
// Deliberately excludes ProjectPath: the key is used for per-repo debounce and
// logging, and folding a project into it would split one repository into two
// independent debounce buckets.
func (r ForgeRepoRef) Key() string {
	return r.Platform + "|" + r.Host + "|" + r.Owner + "/" + r.Repo
}

// FromRemote builds a binding from a parsed remote URL.
func ProjectForgeFromRemote(projectPath string, remote forge.Remote, source string) ProjectForge {
	return ProjectForge{
		ProjectPath: store.NormalizeProjectPath(projectPath),
		Platform:    string(remote.Platform),
		Host:        remote.Host,
		Scheme:      remote.Scheme,
		Owner:       remote.Owner,
		Repo:        remote.Repo,
		Source:      source,
	}
}
