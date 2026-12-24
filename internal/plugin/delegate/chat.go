package delegate

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// The user's own turns compete for the same worker slots, but have no batch:
// they never wake the lead or turn a private answer into a task report.
func (e *engine) scheduleMemberChats() {
	if runtime.Chat == nil {
		return
	}
	rows, err := store.ReadDB().QueryContext(e.ctx, `
		SELECT m.lead_session_id, m.member_id, m.session_id, p.path
		FROM queued_messages q JOIN delegate_members m ON m.session_id=q.session_id
		JOIN chat_sessions l ON l.id=m.lead_session_id AND l.project_id=q.project_id
		JOIN chat_sessions s ON s.id=m.session_id AND s.project_id=l.project_id
		JOIN projects p ON p.id=l.project_id
		WHERE l.archived=0 AND s.archived=0 AND l.deleted_at IS NULL AND s.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM delegate_pauses WHERE lead_session_id=l.id)
		GROUP BY m.session_id ORDER BY MIN(q.id)`)
	if err != nil {
		if e.ctx.Err() == nil {
			slog.Error("delegate: read private queue", "err", err)
		}
		return
	}
	defer func() { _ = rows.Close() }()
	var pending []*runningTask
	for rows.Next() {
		r := &runningTask{}
		if err := rows.Scan(&r.LeadID, &r.MemberID, &r.session, &r.project); err != nil {
			slog.Error("delegate: read queued member", "err", err)
			return
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		return
	}
	for _, r := range pending {
		if e.ctx.Err() != nil || runtime.ShuttingDown() {
			return
		}
		if runtime.Running(r.session) {
			continue
		}
		m, err := memberOf(store.ReadDB(), r.LeadID, r.MemberID)
		if err != nil {
			continue
		}
		r.ID, r.Kind = "chat:"+r.session, m.Zone
		r.workspace = m.WorkspacePath
		if !e.canStartAt(r.taskState, r.project, r.workspace) {
			continue
		}
		owner, created := runtime.Claim(r.session)
		if !created {
			continue
		}
		e.markOverlap(r)
		e.active[r.ID] = r
		e.workers.Add(1)
		go e.runMemberChat(owner, r)
	}
}

func (e *engine) runMemberChat(owner context.Context, r *runningTask) {
	defer e.workers.Done()
	stop := context.AfterFunc(e.ctx, func() { runtime.Pause(r.session) })
	defer stop()
	defer func() {
		e.turns.Delete(r.session)
		e.denied.Delete(r.session)
		var exists bool
		if err := store.ReadDB().QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_sessions WHERE id=?)`, r.session).Scan(&exists); err == nil && !exists {
			if err := store.CleanDeletedDelegateMember(r.session); err != nil {
				slog.Error("delegate: clean deleted chat", "err", err)
			}
		}
		runtime.Changed(r.LeadID)
		select {
		case e.completed <- r.ID:
		case <-e.ctx.Done():
		}
	}()
	runtime.Changed(r.LeadID)
	runtime.Chat(owner, r.session, r.project, r.workspace, func() (string, string, string, string, error) {
		if err := recheckWorktree(r.project, r.workspace); err != nil {
			return "", "", "", "", err
		}
		m, err := prepareChat(owner, r)
		if err != nil {
			return "", "", "", "", err
		}
		a := model.GetAgent(m.AgentID)
		if a == nil {
			return "", "", "", "", sql.ErrNoRows
		}
		e.turns.Store(r.session, memberTurn{owner, m.AutoApprove})
		instructions := fmt.Sprintf("你是委派成员「%s」。这是用户与你的直接对话。请直接回答用户，不得再次派活。", m.Name)
		if m.Brief != "" {
			instructions += "\n职责：" + m.Brief
		}
		if r.workspace != "" {
			instructions += "\n只在已分配的 Git 工作树内操作：" + r.workspace
		}
		if m.Zone == zoneReadonly {
			instructions += "\n你是只读成员，不得修改项目文件。"
		}
		return m.AgentID, a.Backend, readonlyMode(m), instructions, nil
	})
}

func prepareChat(ctx context.Context, r *runningTask) (member, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return member{}, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	var pid int64
	err = tx.QueryRowContext(ctx, `SELECT l.project_id FROM chat_sessions l
		JOIN projects p ON p.id=l.project_id JOIN chat_sessions s ON s.group_id=l.id AND s.project_id=l.project_id
		WHERE l.id=? AND s.id=? AND p.path=? AND l.archived=0 AND s.archived=0
		AND l.deleted_at IS NULL AND s.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM delegate_pauses WHERE lead_session_id=l.id)`,
		r.LeadID, r.session, r.project).Scan(&pid)
	if err != nil {
		return member{}, err
	}
	m, err := memberOf(tx, r.LeadID, r.MemberID)
	if err != nil || !agentAvailable(m.AgentID, pid) || m.Zone != r.Kind {
		return member{}, sql.ErrNoRows
	}
	if err := applyMemberSettings(tx, r.LeadID, m); err != nil {
		return member{}, err
	}
	return m, tx.Commit()
}
