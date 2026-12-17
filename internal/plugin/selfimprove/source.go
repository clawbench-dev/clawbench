package selfimprove

import (
	"database/sql"
	"errors"

	core "clawbench/internal/selfimprove"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// dbsource is the database-backed core.SessionSource. It lives here rather
// than in internal/selfimprove so that package stays free of the database and
// its tests need no fixture schema.
//
// Scope of a pass (SQL is in design §18.1):
//   - single chats only (session_type = 'chat'); group chats, group-member
//     rows and scheduled-task sessions are not the user talking to an
//     assistant and teach nothing.
//   - deleted sessions (deleted_at set) are intentionally included: the
//     design decision is "晚上批量过归档/软删除会话"
//     (docs/plans/2026-12-15-self-improve-builtin-agent-design.md §3) — a
//     lesson buried in a conversation the user chose to delete is still
//     worth learning before the retention purge removes the rows. Do NOT add
//     `AND s.deleted_at IS NULL`; if that product semantics ever changes,
//     update the design doc and this comment together.
//   - archived = 1 covers BOTH archived (deleted_at IS NULL, kept forever) and
//     soft-deleted (deleted_at set, purged after the retention window).
//   - oldest inactive first: COALESCE(deleted_at, updated_at) ascending, so the
//     session closest to being purged is read before it disappears.
type dbsource struct{}

// InstallSource wires the real database reader into the core package. Called
// once from Register, before Start, so a pass never runs without it.
//
// The project path resolver is installed alongside it: the review hands the
// model the project's own description file (AGENTS.md / README.md) so it knows
// what the project IS, and only this package may reach the database that
// answers "which directory is project 7?".
//
// The learning agent is installed too: the pass hands each conversation to a
// built-in agent (design §5) instead of one cheap model call. SetSessionLearner
// takes an interface from internal/selfimprove, and the implementation lives in
// internal/service (it owns the built-in agent), which this package may import.
func InstallSource() {
	core.SetSessionSource(dbsource{})
	core.SetProjectPathResolver(func(id int64) (string, bool) {
		path, ok, err := store.ProjectPathForID(id)
		if err != nil || !ok {
			return "", false
		}
		return path, true
	})
	core.SetSessionLearner(service.NewSelfImproveLearner())
}

// ListPending returns the sessions that still have work: never improved, the
// last pass failed, or messages arrived after the one recorded in the ledger.
//
// NEWEST first (recently archived conversations are the ones the user still has
// in mind) — this is the order the whole pass follows now, the reverse of the
// old "oldest first because it may be purged soon".
//
// The ledger table answers "was this improved already" in the same query, so
// the per-session progress files are no longer consulted here.
func (dbsource) ListPending(projectID int64, limit int) ([]core.SourceSession, error) {
	if limit <= 0 {
		return nil, nil
	}
	query := `SELECT s.id, s.project_id, s.updated_at, s.deleted_at
FROM chat_sessions s
LEFT JOIN self_improve_sessions j ON j.session_id = s.id
WHERE s.session_type = 'chat' AND s.archived = 1
  AND (
    j.session_id IS NULL
    OR j.ok = 0
    OR EXISTS (
      SELECT 1 FROM chat_history h
      WHERE h.session_id = s.id AND h.streaming = 0 AND h.id > j.last_message_id
    )
  )`
	args := make([]any, 0, 2)
	if projectID > 0 {
		query += ` AND s.project_id = ?`
		args = append(args, projectID)
	}
	query += ` ORDER BY COALESCE(s.deleted_at, s.updated_at) DESC, s.id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]core.SourceSession, 0, limit)
	for rows.Next() {
		var (
			s       core.SourceSession
			updated sql.NullTime
			deleted sql.NullTime
		)
		if err := rows.Scan(&s.ID, &s.ProjectID, &updated, &deleted); err != nil {
			return nil, err
		}
		if deleted.Valid {
			s.Deleted = true
			s.InactiveAt = deleted.Time
		} else {
			s.InactiveAt = updated.Time
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Counts answers "how much is left, how much is done" for the panel's
// progress line: Pending is the same set ListPending returns, uncapped (a pass
// takes max_sessions_per_run a night; the backlog is what it is), and Improved
// is how many archived chat sessions have a successful ledger row.
func (dbsource) Counts(projectID int64) (core.WorkCounts, error) {
	var out core.WorkCounts
	scope := `WHERE s.session_type = 'chat' AND s.archived = 1`
	args := make([]any, 0, 2)
	if projectID > 0 {
		scope += ` AND s.project_id = ?`
		args = append(args, projectID)
	}
	pending := `SELECT COUNT(*)
FROM chat_sessions s
LEFT JOIN self_improve_sessions j ON j.session_id = s.id
` + scope + `
  AND (
    j.session_id IS NULL
    OR j.ok = 0
    OR EXISTS (
      SELECT 1 FROM chat_history h
      WHERE h.session_id = s.id AND h.streaming = 0 AND h.id > j.last_message_id
    )
  )`
	if err := store.ReadDB().QueryRow(pending, args...).Scan(&out.Pending); err != nil {
		return core.WorkCounts{}, err
	}
	improved := `SELECT COUNT(*)
FROM chat_sessions s
JOIN self_improve_sessions j ON j.session_id = s.id AND j.ok = 1
` + scope
	if err := store.ReadDB().QueryRow(improved, args...).Scan(&out.Improved); err != nil {
		return core.WorkCounts{}, err
	}
	return out, nil
}

// RecordImprovement writes the ledger row for one session: it was improved,
// and this many items were proposed. A failed pass writes ok = 0 so the session
// is retried next time.
//
// One row per session (the session id is the primary key), so a later pass over
// the same conversation updates the existing row rather than adding another.
func (dbsource) RecordImprovement(rec core.SessionImprovement) error {
	ok := 0
	if rec.OK {
		ok = 1
	}
	_, err := store.WriteExec(
		`INSERT INTO self_improve_sessions (session_id, project_id, proposed, last_message_id, ok, error, improved_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(session_id) DO UPDATE SET
  project_id = excluded.project_id,
  proposed = excluded.proposed,
  last_message_id = excluded.last_message_id,
  ok = excluded.ok,
  error = excluded.error,
  improved_at = excluded.improved_at`,
		rec.SessionID, rec.ProjectID, rec.Proposed, rec.LastMessageID, ok, rec.Error, rec.At.UTC(),
	)
	return err
}

func (dbsource) ReadMessages(sessionID string) ([]core.SourceMessage, error) {
	// A session purged between listing and reading has no rows; that is the
	// normal "it expired mid-pass" case, so an empty slice is returned rather
	// than an error. The column read also proves the session row itself.
	var exists int
	err := store.ReadDB().QueryRow(`SELECT 1 FROM chat_sessions WHERE id = ?`, sessionID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	rows, err := store.ReadDB().Query(
		`SELECT id, role, content, COALESCE(agent_id, ''), created_at
FROM chat_history
WHERE session_id = ? AND streaming = 0
ORDER BY id ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.SourceMessage
	for rows.Next() {
		var (
			m       core.SourceMessage
			created sql.NullTime
		)
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &m.AgentID, &created); err != nil {
			return nil, err
		}
		if created.Valid {
			m.CreatedAt = created.Time
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
