package service

import (
	"context"
	"encoding/json"
	"fmt"

	"clawbench/internal/ai"
	"clawbench/internal/store"
)

const delegateMessageSource = "delegate"

// WakeDelegateQueue lets the scheduler enforce the same project and member
// limits for a private reply as for a task started by the lead.
var WakeDelegateQueue func()

// hasActiveDelegateWork reports whether a delegate lead still has work owned by
// its child sessions or a batch that has not reached the lead queue yet.
//
// Auto-cruise must wait for this work. The lead can finish its own turn while a
// child is still running, and starting a confirmation round at that boundary
// would wake the lead ahead of the delegation result.
func hasActiveDelegateWork(sessionID string) bool {
	if sessionID == "" || !store.ReadDBReady() {
		return false
	}
	var active bool
	err := store.ReadDB().QueryRow(`SELECT EXISTS(
		SELECT 1 FROM delegate_tasks
		WHERE lead_session_id=? AND status IN ('queued','running','paused')
	) OR EXISTS(
		SELECT 1 FROM delegate_batches
		WHERE lead_session_id=? AND state IN ('open','delivering')
	) OR EXISTS(
		SELECT 1 FROM delegate_pauses
		WHERE lead_session_id=?
	) OR EXISTS(
		SELECT 1 FROM queued_messages q
		JOIN delegate_members m ON m.session_id=q.session_id
		WHERE m.lead_session_id=?
	)`, sessionID, sessionID, sessionID, sessionID).Scan(&active)
	return err == nil && active
}

// EnqueueDelegateMessage leaves selection to the ordinary queue consumer.
// Claiming this row by ID could jump ahead of user input on an idle lead.
// A busy lead finishes its turn without a queue_added event or an injection.
func EnqueueDelegateMessage(lead, project, backend, _, queueID, message string) error {
	if _, err := AddQueuedMessage(project, backend, lead, message, nil, queueID, "", delegateMessageSource); err != nil {
		return err
	}
	WakeSessionRunner(lead)
	return nil
}

func enqueueMemberChat(cfg EnqueueStartConfig) error {
	if WakeDelegateQueue == nil || queuePaused(cfg.SessionID) || IsShuttingDown() {
		return fmt.Errorf("delegate member unavailable")
	}
	if cfg.QueueID == "" {
		cfg.QueueID = NewQueueID()
	}
	var files string
	if len(cfg.Files) > 0 {
		data, err := json.Marshal(cfg.Files)
		if err != nil {
			return err
		}
		files = string(data)
	}
	// A project move, pause or deletion must not slip between validation and
	// insertion. The first materialized message can replace a placeholder.
	res, err := store.WriteExec(`INSERT INTO queued_messages
		(session_id, project_id, backend, queue_id, content, files, source, execution_id, sort_order)
		SELECT s.id, s.project_id, s.backend, ?, ?, ?, ?, ?,
			(SELECT COALESCE(MAX(sort_order), 0)+1 FROM queued_messages WHERE session_id=s.id)
		FROM delegate_members m JOIN chat_sessions s ON s.id=m.session_id AND s.group_id=m.lead_session_id
		JOIN chat_sessions l ON l.id=m.lead_session_id AND l.project_id=s.project_id
		JOIN projects p ON p.id=s.project_id WHERE s.id=? AND p.path=?
		AND s.session_type='delegate_member' AND s.agent_id=? AND s.backend=?
		AND l.archived=0 AND s.archived=0 AND l.deleted_at IS NULL AND s.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM delegate_pauses WHERE lead_session_id=l.id)`,
		cfg.QueueID, cfg.Message, files, cfg.Source, cfg.ExecutionID, cfg.SessionID, cfg.ProjectPath, cfg.AgentID, cfg.BackendName)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("inactive delegate member %s", cfg.SessionID)
	}
	emitQueuedMessage(cfg, cfg.QueueID)
	WakeDelegateQueue()
	return nil
}

// RunMemberChat owns a previously claimed member session. Every message goes
// through the ordinary queue, including the first, so mid-turn injection and
// the member scheduler can never both consume the same row.
func RunMemberChat(owner context.Context, sid, project, workspace string, prepare func() (agent, backend, mode, instructions string, err error)) {
	defer FinishClaimedSessionRun(owner, sid)
	cfg := LaunchConfig{SessionID: sid, ProjectPath: project, RunCtx: owner, memberWorkspace: workspace}
	defer handleSessionPanic(cfg, sid)
	defer func() { handleACPCleanup(sid, cfg.AgentID) }()
	RunDrainLoop(DrainConfig{
		Owner: owner, SessionID: sid, ProjectPath: project,
		ExecuteRunWithMessage: func(msgID int64, row QueuedRow) DrainResult {
			if owner.Err() != nil {
				return DrainResult{CancelReason: cancelReasonUser}
			}
			var err error
			cfg.AgentID, cfg.BackendName, cfg.memberMode, cfg.memberInstructions, err = prepare()
			if err != nil {
				return DrainResult{Err: err.Error()}
			}
			cfg.MessageID, cfg.Message, cfg.Files = msgID, row.Content, row.Files
			cfg.QueueID, cfg.ExecutionID = row.QueueID, row.ExecutionID
			return drainResultOf(executeStreamRunShared(owner, cfg))
		},
		MarkDoneAndSendFinal: func(event ai.StreamEvent) { emitDrainEvent(sid, event) },
	}, DrainResult{})
}
