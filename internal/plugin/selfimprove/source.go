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

func (dbsource) ListPending(projectID int64, limit int) ([]core.SourceSession, error) {
	if limit <= 0 {
		return nil, nil
	}
	query := `SELECT id, project_id, updated_at, deleted_at
FROM chat_sessions
WHERE session_type = 'chat' AND archived = 1`
	args := make([]any, 0, 2)
	if projectID > 0 {
		query += ` AND project_id = ?`
		args = append(args, projectID)
	}
	query += ` ORDER BY COALESCE(deleted_at, updated_at) ASC, id ASC LIMIT ?`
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
