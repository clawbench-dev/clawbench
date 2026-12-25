package delegate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/platform"
	"clawbench/internal/store"

	"github.com/google/uuid"
)

type workerRequest struct {
	Action    string `json:"action"`
	Role      string `json:"role"`
	Name      string `json:"name"`
	Worktree  string `json:"worktreePath"`
	SessionID string `json:"sessionId"`
}

// Only allow a live, separately checked out worktree registered by this repo.
// Do this outside the SQLite write lock and recheck when a turn starts.
func validateWorktree(project, requested string) (string, error) {
	if requested == "" {
		return "", nil
	}
	invalidPath := validation("DelegateWorktreeInvalid")
	if !filepath.IsAbs(project) || !filepath.IsAbs(requested) || strings.ContainsAny(requested, "\r\n") {
		return "", invalidPath
	}
	path := store.NormalizeProjectPath(requested)
	if !httpx.IsPathUnderAnyRoot(path) || strings.EqualFold(path, store.NormalizeProjectPath(project)) {
		return "", invalidPath
	}
	if info, err := os.Stat(filepath.Join(path, ".git")); err != nil || !info.Mode().IsRegular() {
		return "", invalidPath
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "worktree", "list", "--porcelain", "-z")
	cmd.Dir = project
	platform.HideWindow(cmd)
	data, err := cmd.Output()
	if err != nil {
		return "", invalidPath
	}
	for _, record := range strings.Split(string(data), "\x00\x00") {
		first, rest, _ := strings.Cut(record, "\x00")
		root, ok := strings.CutPrefix(first, "worktree ")
		if ok && store.NormalizeProjectPath(root) == path && !strings.Contains(rest, "prunable ") {
			return path, nil
		}
	}
	return "", invalidPath
}

func recheckWorktree(project, workspace string) error {
	resolved, err := validateWorktree(project, workspace)
	if err != nil {
		return err
	}
	if resolved != workspace {
		return validation("DelegateWorktreeInvalid")
	}
	return nil
}

func workerName(members []member, base, name string) (string, error) {
	taken := func(s string) bool {
		return slices.ContainsFunc(members, func(m member) bool { return strings.EqualFold(m.Name, s) })
	}
	if name != "" {
		if strings.ContainsAny(name, "\r\n\u0085\u2028\u2029") || strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 32 {
			return "", validation("DelegateMemberName")
		}
		name = strings.TrimSpace(name)
		if taken(name) {
			return "", validation("DelegateMemberDuplicate", "Member", name)
		}
		return name, nil
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		candidate := clip(base, 32-len(suffix)) + suffix
		if !taken(candidate) {
			return candidate, nil
		}
	}
}

func spawnWorker(tx *sql.Tx, lead string, pid int64, g *group, req workerRequest) (memberState, error) {
	var role member
	var names []string
	for _, m := range g.Members {
		if !m.Dynamic && !m.Archived {
			names = append(names, m.Name)
			if strings.EqualFold(m.Name, strings.TrimSpace(req.Role)) {
				role = m
			}
		}
	}
	if role.ID == "" {
		return memberState{}, validation("DelegateUnknownMember", "Member", req.Role, "Names", strings.Join(names, "、"))
	}
	if !agentAvailable(role.AgentID, pid) {
		return memberState{}, validation("DelegateAgentMissing", "Agent", role.AgentID)
	}
	if role.Zone != zoneExecute && req.Worktree != "" {
		return memberState{}, validation("DelegateWorktreeInvalid")
	}
	name, err := workerName(g.Members, role.Name, req.Name)
	if err != nil {
		return memberState{}, err
	}
	role.ID, role.RoleName, role.Name = uuid.NewString(), role.Name, name
	role.Dynamic, role.WorkspacePath = true, req.Worktree
	sid, _, _, err := insertSession(tx, pid, role.agentConfig, name, store.SessionTypeDelegateMember, lead, name)
	if err != nil {
		return memberState{}, err
	}
	if _, err = tx.ExecContext(context.Background(), "INSERT INTO delegate_members(session_id,lead_session_id,member_id) VALUES(?,?,?)", sid, lead, role.ID); err != nil {
		return memberState{}, err
	}
	g.Members = append(g.Members, role)
	return memberState{member: role, SessionID: sid, Status: "idle"}, nil
}

func idleWorker(tx *sql.Tx, lead string, pid int64, g *group, session string) (int, error) {
	ctx := context.Background()
	var mid string
	var busy, archived bool
	err := tx.QueryRowContext(ctx, `SELECT dm.member_id,s.archived,
		EXISTS(SELECT 1 FROM queued_messages WHERE session_id=s.id) OR
		EXISTS(SELECT 1 FROM delegate_tasks WHERE lead_session_id=dm.lead_session_id AND member_id=dm.member_id
			AND status IN ('queued','running','paused'))
		FROM delegate_members dm JOIN chat_sessions s ON s.id=dm.session_id
		WHERE dm.lead_session_id=? AND s.id=? AND s.group_id=? AND s.project_id=?
		AND s.session_type='delegate_member' AND s.deleted_at IS NULL`, lead, session, lead, pid).Scan(&mid, &archived, &busy)
	if err != nil {
		return -1, err
	}
	i := slices.IndexFunc(g.Members, func(m member) bool { return m.ID == mid })
	if i < 0 || g.Members[i].Archived != archived {
		return -1, sql.ErrNoRows
	}
	if busy || runtime.Running(session) {
		return -1, validation("DelegateWorkerBusy")
	}
	return i, nil
}

func changeWorker(tx *sql.Tx, lead string, pid int64, g *group, req workerRequest) (memberState, error) {
	if req.Action == "create" {
		return spawnWorker(tx, lead, pid, g, req)
	}
	i, err := idleWorker(tx, lead, pid, g, req.SessionID)
	if err != nil {
		return memberState{}, err
	}
	m := g.Members[i]
	out := memberState{member: m, SessionID: req.SessionID, Status: "idle"}
	switch {
	case req.Action == "archive" && !m.Archived:
		if !m.Dynamic {
			// Keep the old identity with its reports. The configured role is now
			// unbound and opens a fresh timeline on its next assignment.
			g.Members[i].ID = uuid.NewString()
			m.RoleName, m.Dynamic = m.Name, true
			g.Members = append(g.Members, m)
			i = len(g.Members) - 1
		}
		m.Archived, out.Status = true, "archived"
	case req.Action == "restore" && m.Archived:
		if !agentAvailable(m.AgentID, pid) {
			return out, validation("DelegateAgentMissing", "Agent", m.AgentID)
		}
		if slices.ContainsFunc(g.Members, func(other member) bool { return !other.Archived && strings.EqualFold(other.Name, m.Name) }) {
			m.Name, err = workerName(g.Members, m.RoleName, "")
			if err != nil {
				return out, err
			}
		}
		m.Archived = false
	case req.Action == "delete" && m.Archived:
		if deleteErr := removeWorker(tx, lead, m.ID, req.SessionID); deleteErr != nil {
			return out, deleteErr
		}
		g.Members = slices.Delete(g.Members, i, i+1)
		out.Status = "deleted"
		return out, nil
	default:
		return out, validation("DelegateWorkerAction")
	}
	g.Members[i], out.member = m, m
	_, err = tx.ExecContext(context.Background(), "UPDATE chat_sessions SET archived=?, agent_name=?, updated_at=CURRENT_TIMESTAMP WHERE id=?", m.Archived, m.Name, req.SessionID)
	return out, err
}

func removeWorker(tx *sql.Tx, lead, mid, session string) error {
	ctx := context.Background()
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM delegate_tasks t JOIN delegate_batches b ON b.id=t.batch_id
		WHERE t.lead_session_id=? AND t.member_id=? AND b.state!='delivered')`, lead, mid).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return validation("DelegateWorkerBusy")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM delegate_tasks WHERE lead_session_id=? AND member_id=?", lead, mid); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM delegate_batches WHERE lead_session_id=? AND state='delivered'
		AND NOT EXISTS (SELECT 1 FROM delegate_tasks WHERE batch_id=delegate_batches.id)`, lead); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM delegate_members WHERE session_id=?", session); err != nil {
		return err
	}
	return runtime.HardDelete(tx, session)
}

func manageWorker(lead string, pid int64, req workerRequest) (memberState, error) {
	if req.Action == "create" {
		path, err := validateWorktree(store.GetSessionProjectPath(lead), req.Worktree)
		if err != nil {
			return memberState{}, err
		}
		req.Worktree = path
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return memberState{}, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	ctx := context.Background()
	var exists int
	if leadErr := tx.QueryRowContext(ctx, `SELECT 1 FROM chat_sessions WHERE id=? AND project_id=? AND archived=0 AND deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM delegate_pauses WHERE lead_session_id=?)`, lead, pid, lead).Scan(&exists); leadErr != nil {
		return memberState{}, leadErr
	}
	g, err := snapshotFrom(tx, lead)
	if err != nil {
		return memberState{}, err
	}
	out, err := changeWorker(tx, lead, pid, &g, req)
	if err != nil {
		return out, err
	}
	active := 0
	for _, m := range g.Members {
		if m.Dynamic && !m.Archived {
			active++
		}
	}
	if active > 16 {
		return out, validation("DelegateWorkerLimit")
	}
	raw, err := json.Marshal(g.groupConfig)
	if err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE delegate_sessions SET snapshot_json=? WHERE session_id=?", string(raw), lead); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func workersRoute(w http.ResponseWriter, r *http.Request, lead string) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if middleware.ClassifyMCPToken(r) != middleware.MCPAuthNone {
		if caller, ok := leadCaller(r); !ok || caller != lead {
			httpx.WriteLocalizedErrorf(w, r, 403, "DelegateLeadOnly")
			return
		}
	}
	if !ownsSession(r, lead) {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateNotFound")
		return
	}
	pid, ok := projectID(w, r)
	var req workerRequest
	if !ok || !httpx.DecodeJSON(w, r, &req) || (req.Action == "delete" && !requireUser(w, r)) {
		return
	}
	out, err := manageWorker(lead, pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if req.Action == "archive" && runtime.CloseMember != nil {
		runtime.CloseMember(out.SessionID)
	}
	runtime.Changed(lead)
	httpx.WriteJSON(w, 200, out)
}
