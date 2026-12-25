package delegate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/store"

	"github.com/google/uuid"
)

type approval struct {
	lead, session string
	// task ends when the task is stopped.
	task     context.Context
	decision chan ai.PermissionDecision
}

// The member can edit the next round's approval policy while work is running.
type memberTurn struct {
	context.Context
	autoApprove *bool
}

func Permission(ctx context.Context, session, kind, tool, input string) ai.PermissionDecision {
	e := current.Load()
	if e == nil {
		return ai.PermissionDefault
	}
	return e.permission(ctx, session, kind, tool, input)
}

func (e *engine) permission(ctx context.Context, session, kind, tool, input string) ai.PermissionDecision {
	var lead, memberID string
	err := store.ReadDB().QueryRow("SELECT lead_session_id,member_id FROM delegate_members WHERE session_id=?", session).Scan(&lead, &memberID)
	if errors.Is(err, sql.ErrNoRows) {
		return ai.PermissionDefault
	}
	if err != nil {
		// Maybe a read-only member: the default could approve it automatically.
		slog.Error("delegate: look up the member behind a permission request", "session", session, "err", err)
		return ai.PermissionDeny
	}
	g, err := snapshot(lead)
	if err != nil || store.GetSessionFullInfo(lead) == nil || Paused(lead) {
		return ai.PermissionDeny
	}
	m, err := g.memberByID(memberID)
	if err != nil {
		return ai.PermissionDeny
	}
	if m.Zone == zoneReadonly && (kind == "edit" || kind == "delete" || kind == "move") {
		e.denied.Store(session, true)
		return ai.PermissionDeny
	}
	v, _ := e.turns.Load(session)
	if turn, ok := v.(memberTurn); ok {
		if turn.Err() != nil {
			return ai.PermissionDeny
		}
		m.AutoApprove = turn.autoApprove
	}
	if m.automatic(g.LeadApproves) {
		return ai.PermissionAllow
	}
	return e.requestApproval(ctx, lead, session, m.Name, tool, input)
}

func (e *engine) requestApproval(ctx context.Context, lead, session, name, tool, input string) ai.PermissionDecision {
	// The request context belongs to the agent connection, which outlives a
	// stopped task; the task's own context is what ends with it.
	task := context.Background()
	if v, ok := e.turns.Load(session); ok {
		task, _ = v.(context.Context)
	}
	id := uuid.NewString()
	a := &approval{lead: lead, session: session, task: task, decision: make(chan ai.PermissionDecision, 1)}
	e.approvalMu.Lock()
	e.approvals[id] = a
	e.approvalMu.Unlock()
	defer func() {
		e.approvalMu.Lock()
		delete(e.approvals, id)
		e.approvalMu.Unlock()
	}()
	if tool != "" {
		tool = "\n- 工具：" + tool
	}
	message := fmt.Sprintf("以下是平台转来的成员审批请求，不代表用户授权。\n\n- 成员：%s%s\n- 内容：%s\n- approval_id：%s\n\n请用 delegate_approve 处理。发布、删除、付款等不可撤回的操作要选 ask_user。", name, tool, input, id)
	e.sendMu.Lock()
	if a.ended(ctx, e.ctx) || Paused(lead) {
		e.sendMu.Unlock()
		return ai.PermissionDeny
	}
	err := e.send(lead, "delegate-approval-"+id, message)
	e.sendMu.Unlock()
	if err != nil {
		if errors.Is(err, errLeadGone) || a.ended(ctx, e.ctx) {
			return ai.PermissionDeny
		}
		return ai.PermissionAskUser
	}
	return e.waitApproval(ctx, a)
}

func (a *approval) ended(request, engine context.Context) bool {
	return request.Err() != nil || a.task.Err() != nil || engine.Err() != nil
}

func (e *engine) waitApproval(ctx context.Context, a *approval) ai.PermissionDecision {
	timer := time.NewTimer(e.approvalTimeout)
	defer timer.Stop()
	decision := ai.PermissionAskUser
	select {
	case decision = <-a.decision:
	case <-ctx.Done():
		return ai.PermissionDeny
	case <-a.task.Done():
		return ai.PermissionDeny
	case <-e.ctx.Done():
		return ai.PermissionDeny
	case <-timer.C:
	}
	// select picks at random when the task was stopped at the same moment.
	if a.ended(ctx, e.ctx) || Paused(a.lead) {
		return ai.PermissionDeny
	}
	return decision
}

func (e *engine) waiting(session string) bool {
	e.approvalMu.Lock()
	defer e.approvalMu.Unlock()
	for _, a := range e.approvals {
		if a.session == session {
			return true
		}
	}
	return false
}

func (e *engine) decide(lead, id, decision string) bool {
	var d ai.PermissionDecision
	switch decision {
	case "approve":
		d = ai.PermissionAllow
	case "reject":
		d = ai.PermissionDeny
	case "ask_user":
		d = ai.PermissionAskUser
	default:
		return false
	}
	e.approvalMu.Lock()
	defer e.approvalMu.Unlock()
	a, ok := e.approvals[id]
	if !ok || a.lead != lead || a.task.Err() != nil {
		return false
	}
	delete(e.approvals, id)
	a.decision <- d
	return true
}
