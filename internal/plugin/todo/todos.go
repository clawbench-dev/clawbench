package todo

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/store"
)

// Todo is one todo row, in the shape the API returns.
type Todo struct {
	ID              int64  `json:"id"`
	ProjectID       int64  `json:"projectId"`
	ProjectPath     string `json:"projectPath"`
	ProjectName     string `json:"projectName"`
	Title           string `json:"title"`
	Detail          string `json:"detail"`
	Status          string `json:"status"`
	DueDate         string `json:"dueDate"`
	SourceSessionID string `json:"sourceSessionId"`
	SourceMessageID int64  `json:"sourceMessageId"`
	SourceAgentID   string `json:"sourceAgentId"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
	DoneAt          string `json:"doneAt"`
}

const (
	statusOpen = "open"
	statusDone = "done"

	maxTitleRunes  = 200
	maxDetailRunes = 4000
)

var (
	errTodoNotFound = errors.New("todo not found")
	errTodoInvalid  = errors.New("invalid todo")
)

func todoTimestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// escapeLike escapes the LIKE wildcards so a search for "50%" does not match
// everything. Uses '\' as the escape character (SQLite: ESCAPE '\').
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// validDueDate reports whether d is "" or a real YYYY-MM-DD date.
func validDueDate(d string) bool {
	if d == "" {
		return true
	}
	if len(d) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", d)
	return err == nil
}

// listTodos reads the list. projectID = 0 means all projects; status "" or
// "all" means every status; q matches title or detail (case-insensitive) and
// ignores status when present.
func listTodos(projectID int64, status, q string) ([]Todo, error) {
	if !store.ReadDBReady() {
		return []Todo{}, nil
	}
	var conds []string
	var args []any
	if projectID > 0 {
		conds = append(conds, "t.project_id = ?")
		args = append(args, projectID)
	}
	q = strings.TrimSpace(q)
	if q != "" {
		conds = append(conds, `(LOWER(t.title) LIKE ? ESCAPE '\' OR LOWER(t.detail) LIKE ? ESCAPE '\')`)
		pat := "%" + strings.ToLower(escapeLike(q)) + "%"
		args = append(args, pat, pat)
	} else if s := strings.ToLower(strings.TrimSpace(status)); s == statusOpen || s == statusDone {
		conds = append(conds, "t.status = ?")
		args = append(args, s)
	}
	query := `SELECT t.id, t.project_id, COALESCE(p.path, ''), t.title, t.detail, t.status,
			t.due_date, t.source_session_id, t.source_message_id, t.source_agent_id,
			t.created_at, t.updated_at, t.done_at
		FROM todos t
		LEFT JOIN projects p ON p.id = t.project_id`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY t.created_at DESC, t.id DESC"
	rows, err := store.ReadDB().Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list todos: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Todo{}
	for rows.Next() {
		var t Todo
		if err := rows.Scan(&t.ID, &t.ProjectID, &t.ProjectPath, &t.Title, &t.Detail, &t.Status,
			&t.DueDate, &t.SourceSessionID, &t.SourceMessageID, &t.SourceAgentID,
			&t.CreatedAt, &t.UpdatedAt, &t.DoneAt); err != nil {
			return nil, fmt.Errorf("scan todo: %w", err)
		}
		t.ProjectName = projectBaseName(t.ProjectPath)
		out = append(out, t)
	}
	return out, rows.Err()
}

func projectBaseName(p string) string {
	p = strings.TrimRight(p, "/\\")
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// countOpen counts open todos, for the dock badge. projectID = 0 counts all.
func countOpen(projectID int64) (int, error) {
	if !store.ReadDBReady() {
		return 0, nil
	}
	q := "SELECT COUNT(*) FROM todos WHERE status = 'open'"
	var args []any
	if projectID > 0 {
		q += " AND project_id = ?"
		args = append(args, projectID)
	}
	var n int
	if err := store.ReadDB().QueryRow(q, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count open todos: %w", err)
	}
	return n, nil
}

func getTodo(id int64) (*Todo, error) {
	if !store.ReadDBReady() {
		return nil, errTodoNotFound
	}
	row := store.ReadDB().QueryRow(`SELECT t.id, t.project_id, COALESCE(p.path, ''), t.title, t.detail, t.status,
			t.due_date, t.source_session_id, t.source_message_id, t.source_agent_id,
			t.created_at, t.updated_at, t.done_at
		FROM todos t
		LEFT JOIN projects p ON p.id = t.project_id
		WHERE t.id = ?`, id)
	var t Todo
	err := row.Scan(&t.ID, &t.ProjectID, &t.ProjectPath, &t.Title, &t.Detail, &t.Status,
		&t.DueDate, &t.SourceSessionID, &t.SourceMessageID, &t.SourceAgentID,
		&t.CreatedAt, &t.UpdatedAt, &t.DoneAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errTodoNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get todo: %w", err)
	}
	t.ProjectName = projectBaseName(t.ProjectPath)
	return &t, nil
}

type todoCreate struct {
	ProjectID       int64
	Title           string
	Detail          string
	DueDate         string
	SourceSessionID string
	SourceMessageID int64
	SourceAgentID   string
}

func createTodo(c todoCreate) (*Todo, error) {
	title, err := validateTitle(c.Title)
	if err != nil {
		return nil, err
	}
	detail, err := validateDetail(c.Detail)
	if err != nil {
		return nil, err
	}
	due := strings.TrimSpace(c.DueDate)
	if !validDueDate(due) {
		return nil, fmt.Errorf("%w: dueDate must be YYYY-MM-DD or empty", errTodoInvalid)
	}
	now := todoTimestamp(time.Now())
	res, err := store.WriteExec(`INSERT INTO todos
			(project_id, title, detail, status, due_date, source_session_id, source_message_id, source_agent_id, created_at, updated_at, done_at)
		VALUES (?, ?, ?, 'open', ?, ?, ?, ?, ?, ?, '')`,
		c.ProjectID, title, detail, due, c.SourceSessionID, c.SourceMessageID, c.SourceAgentID, now, now)
	if err != nil {
		return nil, fmt.Errorf("create todo: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create todo id: %w", err)
	}
	return getTodo(id)
}

type todoPatch struct {
	Title   *string
	Detail  *string
	Status  *string
	DueDate *string
}

// validateTitle 校验标题（必填、≤ 200 字），返回 trim 后的值。
func validateTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if title == "" {
		return "", fmt.Errorf("%w: title is required", errTodoInvalid)
	}
	if n := len([]rune(title)); n > maxTitleRunes {
		return "", fmt.Errorf("%w: title is %d characters, over the %d-character limit", errTodoInvalid, n, maxTitleRunes)
	}
	return title, nil
}

// validateDetail 校验说明（≤ 4000 字），返回 trim 后的值。
func validateDetail(raw string) (string, error) {
	detail := strings.TrimSpace(raw)
	if n := len([]rune(detail)); n > maxDetailRunes {
		return "", fmt.Errorf("%w: detail is %d characters, over the %d-character limit", errTodoInvalid, n, maxDetailRunes)
	}
	return detail, nil
}

// validateStatus 校验状态只能是 open / done（别把未知值静默改成 open）。
func validateStatus(raw string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(raw))
	if st != statusOpen && st != statusDone {
		return "", fmt.Errorf("%w: status must be open or done", errTodoInvalid)
	}
	return st, nil
}

func updateTodo(id int64, p todoPatch) (*Todo, error) {
	t, err := getTodo(id)
	if err != nil {
		return nil, err
	}
	var sets []string
	var args []any
	now := todoTimestamp(time.Now())
	if p.Title != nil {
		title, err := validateTitle(*p.Title)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "title = ?")
		args = append(args, title)
	}
	if p.Detail != nil {
		detail, err := validateDetail(*p.Detail)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "detail = ?")
		args = append(args, detail)
	}
	if p.DueDate != nil {
		due := strings.TrimSpace(*p.DueDate)
		if !validDueDate(due) {
			return nil, fmt.Errorf("%w: dueDate must be YYYY-MM-DD or empty", errTodoInvalid)
		}
		sets = append(sets, "due_date = ?")
		args = append(args, due)
	}
	if p.Status != nil {
		st, err := validateStatus(*p.Status)
		if err != nil {
			return nil, err
		}
		sets = append(sets, "status = ?")
		args = append(args, st)
		if st == statusDone && t.Status != statusDone {
			sets = append(sets, "done_at = ?")
			args = append(args, now)
		} else if st == statusOpen {
			sets = append(sets, "done_at = ''")
		}
	}
	if len(sets) == 0 {
		return t, nil
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now)
	args = append(args, id)
	if _, err := store.WriteExec("UPDATE todos SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...); err != nil {
		return nil, fmt.Errorf("update todo: %w", err)
	}
	return getTodo(id)
}

func deleteTodo(id int64) error {
	res, err := store.WriteExec("DELETE FROM todos WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete todo: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errTodoNotFound
	}
	return nil
}

// GetTodoTitle 供确认弹窗描述用（cmd/server 注入给 confirm.SetTodoTitleLookup）。
func GetTodoTitle(id int64) (string, error) {
	t, err := getTodo(id)
	if err != nil {
		return "", err
	}
	return t.Title, nil
}
