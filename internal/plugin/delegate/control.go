package delegate

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"clawbench/internal/ai"
	"clawbench/internal/httpx"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/google/uuid"
)

type controlRequest struct {
	lead  string
	pause bool
	done  chan error
}

func controlRoute(w http.ResponseWriter, r *http.Request, lead, action string) {
	if !requireUser(w, r) || !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if !ownsSession(r, lead) || (action != "pause" && action != "resume") {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateNotFound")
		return
	}
	if _, err := snapshot(lead); err != nil {
		writeError(w, r, err)
		return
	}
	e := current.Load()
	if e == nil || runtime.ShuttingDown() {
		httpx.WriteLocalizedErrorf(w, r, 503, "DelegateUnavailable")
		return
	}
	e.handleControl(w, r, controlRequest{lead, action == "pause", make(chan error, 1)})
}

func (e *engine) handleControl(w http.ResponseWriter, r *http.Request, req controlRequest) {
	select {
	case e.controls <- req:
	case <-r.Context().Done():
		return
	case <-e.ctx.Done():
		httpx.WriteLocalizedErrorf(w, r, 503, "DelegateUnavailable")
		return
	}
	select {
	case err := <-req.done:
		if err != nil {
			writeError(w, r, err)
			return
		}
		httpx.WriteJSON(w, 200, map[string]bool{"paused": req.pause})
	case <-e.ctx.Done():
		httpx.WriteLocalizedErrorf(w, r, 503, "DelegateUnavailable")
	case <-r.Context().Done():
	}
}

// Background turns and the queue reaper can claim a member directly.
// Keep this lookup in sync with service.queueBlockedTx.
func Paused(session string) bool {
	if !store.DBReady() {
		return false
	}
	var paused bool
	err := store.ReadDB().QueryRow(`SELECT EXISTS(
		SELECT 1 FROM delegate_pauses WHERE lead_session_id IN
		(?, (SELECT lead_session_id FROM delegate_members WHERE session_id=?)))`, session, session).Scan(&paused)
	return err != nil || paused
}

// Only the scheduler changes group state. A pause survives a restart, and
// never produces the cancelled-result batches of individual task stops.
func (e *engine) control(lead string, pause bool) error {
	if store.GetSessionFullInfo(lead) == nil {
		return sql.ErrNoRows
	}
	if pause {
		e.sendMu.Lock()
		defer e.sendMu.Unlock()
		ids, err := pauseGroup(lead)
		if err != nil {
			return err
		}
		runtime.Pause(lead)
		for _, r := range e.active {
			if r.LeadID == lead {
				r.stopped.Store(true)
				runtime.Pause(r.session)
			}
		}
		if len(ids) > 0 {
			ws.EmitToSession(lead, ai.StreamEvent{Type: "queue_cancel", QueueEvent: &ai.QueueEventData{SessionID: lead, QueueIDs: ids}})
		}
	} else {
		queued, err := resumeGroup(lead)
		if err != nil {
			return err
		}
		if queued {
			runtime.ResumeQueue(lead)
		}
	}
	runtime.Changed(lead)
	return nil
}

func pauseGroup(lead string) ([]string, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	ctx := context.Background()
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO delegate_pauses(lead_session_id,resume_lead) VALUES(?,?)`, lead, runtime.Running(lead)); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE delegate_tasks SET status='paused' WHERE lead_session_id=? AND status IN ('running','queued')`, lead); err != nil {
		return nil, err
	}
	// Approval IDs expire with their worker. Preserve user messages and
	// already queued results, in their original order.
	rows, err := tx.QueryContext(ctx, `DELETE FROM queued_messages WHERE session_id=? AND source='delegate' AND queue_id LIKE 'delegate-approval-%' RETURNING queue_id`, lead)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, tx.Commit()
}

func resumeGroup(lead string) (bool, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return false, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	ctx := context.Background()
	var interrupted bool
	err = tx.QueryRowContext(ctx, "DELETE FROM delegate_pauses WHERE lead_session_id=? RETURNING resume_lead", lead).Scan(&interrupted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE delegate_tasks SET status='queued' WHERE lead_session_id=? AND status='paused'`, lead); err != nil {
		return false, err
	}
	// If the lead was the only unfinished work, give it one continuation.
	// Otherwise a queued message or the pending batch will wake it naturally.
	if interrupted {
		_, err = tx.ExecContext(ctx, `INSERT INTO queued_messages(session_id,project_id,backend,queue_id,content,source)
			SELECT id,project_id,backend,?,?,'delegate' FROM chat_sessions s WHERE id=? AND archived=0
			AND NOT EXISTS (SELECT 1 FROM queued_messages WHERE session_id=s.id)
			AND NOT EXISTS (SELECT 1 FROM delegate_batches WHERE lead_session_id=s.id AND state!='delivered')`,
			"delegate-resume-"+uuid.NewString(), "委派已继续。请先核实已有进度和成员状态，从上次中断处继续，不要重复已完成的操作。这不是新的用户授权。", lead)
		if err != nil {
			return false, err
		}
	}
	var queued bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM queued_messages WHERE session_id=?)`, lead).Scan(&queued); err != nil {
		return false, err
	}
	return queued, tx.Commit()
}
