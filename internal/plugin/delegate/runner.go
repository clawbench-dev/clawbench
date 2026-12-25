package delegate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"

	"clawbench/internal/ai"
	"clawbench/internal/cardtext"
	"clawbench/internal/chatcontent"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/platform"
	"clawbench/internal/store"
)

var errMemberMissing = errors.New("成员不存在")

type runningTask struct {
	taskState
	project, session string
	workspace        string
	stopped          atomic.Bool
	executeOverlap   atomic.Bool
}

const (
	statusFailed    = "failed"
	statusCancelled = "cancelled"
	// stopReasonCancelled is the ACP stop reason of a turn the agent gave up.
	stopReasonCancelled = "cancelled"
)

type stopRequest struct {
	id   string
	done chan error
}

func (e *engine) requestStop(ctx context.Context, id string) error {
	req := stopRequest{id, make(chan error, 1)}
	select {
	case e.stops <- req:
	case <-ctx.Done():
		return ctx.Err()
	case <-e.ctx.Done():
		return e.ctx.Err()
	}
	select {
	case err := <-req.done:
		return err
	case <-e.ctx.Done():
		return e.ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *engine) stopTask(id string) error {
	if r := e.active[id]; r != nil {
		r.stopped.Store(true)
		runtime.Cancel(r.session)
	}
	_, err := store.WriteExec("UPDATE delegate_tasks SET status='cancelled',finished_at=CURRENT_TIMESTAMP WHERE id=? AND status IN ('queued','paused')", id)
	return err
}

func (e *engine) canStart(t taskState, project string) bool {
	return e.canStartAt(t, project, "")
}

func (r *runningTask) conflictsWith(project, workspace string) bool {
	if strings.EqualFold(r.project, project) && (workspace == "" || r.workspace == "") {
		return true
	}
	return (workspace != "" && (strings.EqualFold(workspace, r.workspace) || strings.EqualFold(workspace, r.project))) ||
		(r.workspace != "" && strings.EqualFold(r.workspace, project))
}

func (e *engine) canStartAt(t taskState, project, workspace string) bool {
	readers := 0
	for _, r := range e.active {
		if r.LeadID == t.LeadID && r.MemberID == t.MemberID {
			return false
		}
		if t.Kind == kindExecute && r.Kind == kindExecute && r.conflictsWith(project, workspace) {
			return false
		}
		if r.LeadID == t.LeadID && r.Kind != kindExecute {
			readers++
		}
	}
	return t.Kind == kindExecute || readers < 4
}

func (e *engine) schedule() {
	for id, r := range e.active {
		if !r.stopped.Load() && store.GetSessionFullInfo(r.LeadID) == nil {
			_ = e.stopTask(id)
		}
	}
	e.scheduleMemberChats()
	tasks, err := queryTasks("WHERE status='queued' ORDER BY rowid")
	if err != nil {
		slog.Error("delegate: read queued tasks", "err", err)
		return
	}
	for _, t := range tasks {
		if e.ctx.Err() != nil || runtime.ShuttingDown() {
			return
		}
		if store.GetSessionFullInfo(t.LeadID) == nil {
			_ = e.stopTask(t.ID)
			continue
		}
		if err := e.start(t); err != nil {
			e.finish(t.ID, statusFailed, "", err.Error(), "")
		}
	}
}

// start launches a queued task unless something it has to wait for is running.
// An error means the task can never run.
func (e *engine) start(t taskState) error {
	project := store.GetSessionProjectPath(t.LeadID)
	role, err := memberOf(store.ReadDB(), t.LeadID, t.MemberID)
	if err != nil {
		return err
	}
	workspace := role.WorkspacePath
	if !e.canStartAt(t, project, workspace) {
		return nil
	}
	if pathErr := recheckWorktree(project, workspace); pathErr != nil {
		return pathErr
	}
	sid, err := memberSession(t.LeadID, project, t.MemberID)
	if err != nil {
		return err
	}
	owner, created := runtime.Claim(sid)
	if !created {
		return nil
	}
	m, err := claimTask(t)
	if err != nil {
		runtime.Finish(owner, sid)
		slog.Error("delegate: claim task", "err", err)
		return nil
	}
	r := &runningTask{taskState: t, project: project, session: sid, workspace: workspace}
	if g, err := snapshot(t.LeadID); err == nil {
		r.SummaryLimit = g.SummaryLimit
	}
	e.markOverlap(r)
	e.active[t.ID] = r
	e.workers.Add(1)
	go func() {
		defer e.workers.Done()
		defer func() {
			runtime.Finish(owner, sid)
			select {
			case e.completed <- t.ID:
			case <-e.ctx.Done():
			}
		}()
		e.run(owner, r, m)
	}()
	return nil
}

// markOverlap notes which read-only tasks share the project with a writer, whose
// changes must not be blamed on them.
func (e *engine) markOverlap(r *runningTask) {
	for _, other := range e.active {
		if other.project != r.project {
			continue
		}
		if r.Kind == kindExecute && other.Kind != kindExecute {
			other.executeOverlap.Store(true)
		}
		if r.Kind != kindExecute && other.Kind == kindExecute {
			r.executeOverlap.Store(true)
		}
	}
}

func memberOf(q rowQueryer, leadID, memberID string) (member, error) {
	g, err := snapshotFrom(q, leadID)
	if err != nil {
		return member{}, err
	}
	return g.memberByID(memberID)
}

func (g group) memberByID(memberID string) (member, error) {
	i := slices.IndexFunc(g.Members, func(m member) bool { return m.ID == memberID })
	if i < 0 || g.Members[i].Archived {
		return member{}, errMemberMissing
	}
	return g.Members[i], nil
}

// claimTask marks a task as running and returns its member as configured now.
// The caller holds the member session's run. Replacing a deleted agent looks for
// runs under the same write lock, so it either finished before this read or
// sees the run and refuses.
func claimTask(t taskState) (member, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return member{}, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	m, err := memberOf(tx, t.LeadID, t.MemberID)
	if err != nil {
		return member{}, err
	}
	res, err := tx.ExecContext(context.Background(), "UPDATE delegate_tasks SET status='running',started_at=CURRENT_TIMESTAMP WHERE id=? AND status='queued'", t.ID)
	if err != nil {
		return member{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return member{}, sql.ErrNoRows
	}
	if err := applyMemberSettings(tx, t.LeadID, m); err != nil {
		return member{}, err
	}
	return m, tx.Commit()
}

func memberSession(leadID, project, memberID string) (string, error) {
	pid, err := store.ProjectIDForPath(project)
	if err != nil {
		return "", err
	}
	return openMemberSession(leadID, pid, memberID)
}

func openMemberSession(leadID string, pid int64, memberID string) (string, error) {
	tx, err := store.WriteBegin()
	if err != nil {
		return "", err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	var exists int
	if lookupErr := tx.QueryRowContext(context.Background(), `SELECT 1 FROM chat_sessions
		WHERE id=? AND project_id=? AND archived=0 AND deleted_at IS NULL`, leadID, pid).Scan(&exists); lookupErr != nil {
		return "", lookupErr
	}
	var id string
	m, err := memberOf(tx, leadID, memberID)
	if err != nil {
		return "", err
	}
	err = tx.QueryRowContext(context.Background(), "SELECT session_id FROM delegate_members WHERE lead_session_id=? AND member_id=?", leadID, memberID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !agentAvailable(m.AgentID, pid) {
		return "", sql.ErrNoRows
	}
	id, _, _, err = insertSession(tx, pid, m.agentConfig, m.Name, store.SessionTypeDelegateMember, leadID, m.Name)
	if err == nil {
		_, err = tx.ExecContext(context.Background(), "INSERT INTO delegate_members(session_id,lead_session_id,member_id) VALUES(?,?,?)", id, leadID, m.ID)
	}
	if err == nil {
		err = tx.Commit()
	}
	return id, err
}

func readonlyMode(m member) string {
	if m.Zone != zoneReadonly {
		return m.ModeID
	}
	if state := ai.GetAgentCapabilityRegistry().GetModeState(m.AgentID, ""); state != nil {
		for _, preferred := range []string{"read-only", "plan", model.ModeRead} {
			for _, mode := range state.AvailableModes {
				if mode.ID == preferred {
					return mode.ID
				}
			}
		}
	}
	return ""
}

func (e *engine) run(owner context.Context, r *runningTask, m member) {
	ctx, cancel := context.WithCancel(owner)
	defer cancel()
	stop := context.AfterFunc(e.ctx, cancel)
	defer stop()
	e.turns.Store(r.session, memberTurn{ctx, m.AutoApprove})
	defer e.turns.Delete(r.session)
	var status, result, failure, warning string
	defer func() {
		if e.ctx.Err() != nil || runtime.ShuttingDown() {
			status, failure = statusFailed, "服务重启，任务中断"
		} else if r.stopped.Load() || owner.Err() != nil || store.GetSessionFullInfo(r.LeadID) == nil {
			status, failure = statusCancelled, ""
		}
		// A late cancellation after a rapid pause/resume must not finish
		// the queued retry. The scheduler keeps this member busy until exit.
		e.finishRunning(r.ID, status, result, failure, warning)
		if store.GetSessionFullInfoAny(r.session) == nil {
			if err := store.CleanDeletedDelegateMember(r.session); err != nil {
				slog.Error("delegate: clean deleted member history", "session", r.session, "err", err)
			}
		}
	}()
	before, ok := [32]byte{}, false
	if m.Zone == zoneReadonly {
		before, ok = fingerprint(ctx, r.project)
	}
	status, result, failure = e.work(ctx, r, m)
	if ok {
		if after, got := fingerprint(ctx, r.project); got && before != after && !r.executeOverlap.Load() {
			warning = i18n.T(i18n.LocalizerForLocale(model.Language), "DelegateReadonlyFilesChanged")
		}
	}
}

func (e *engine) work(ctx context.Context, r *runningTask, m member) (status, result, failure string) {
	a := model.GetAgent(m.AgentID)
	if a == nil {
		return statusFailed, "", "智能体不存在：" + m.AgentID
	}
	if ctx.Err() != nil || store.GetSessionFullInfo(r.LeadID) == nil {
		return statusCancelled, "", ""
	}
	res, denied := e.turn(ctx, r, m, a.Backend, "")
	if denied && (res.CancelReason != "" || res.StopReason == stopReasonCancelled) && ctx.Err() == nil && !runtime.ShuttingDown() {
		res, _ = e.turn(ctx, r, m, a.Backend, "你是只读成员，编辑已被拒绝；请不要改文件，直接给出文字结论")
	}
	return outcome(r.session, res)
}

// turn runs one turn of the member and reports whether an edit was refused.
func (e *engine) turn(ctx context.Context, r *runningTask, m member, backend, retry string) (TurnResult, bool) {
	e.denied.Delete(r.session)
	prompt, message := retry, retry
	if retry == "" {
		prompt, message = taskMessage(m, r.taskState), r.Task
		if r.Acceptance != "" {
			message += "\n\n验收要求：" + r.Acceptance
		}
	}
	res := e.runTurn(ctx, Turn{
		Session: r.session, Project: r.project, Workspace: r.workspace,
		Backend: backend, Agent: m.AgentID, Model: m.Model, Effort: m.ThinkingEffort, Mode: readonlyMode(m),
		Prompt: prompt, Message: message,
	})
	_, denied := e.denied.LoadAndDelete(r.session)
	return res, denied
}

func outcome(session string, res TurnResult) (status, result, failure string) {
	var raw string
	if res.MsgID != 0 {
		_ = store.ReadDB().QueryRow("SELECT content FROM chat_history WHERE session_id=? AND id=?", session, res.MsgID).Scan(&raw)
	}
	var envelope struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	_ = json.Unmarshal([]byte(raw), &envelope)
	if res.Asked {
		questions := cardtext.PlainText(cardtext.AskQuestions(envelope.Blocks))
		if questions == "" {
			questions = chatcontent.ExtractPlainText(raw)
		}
		return "needs_input", questions, ""
	}
	switch res.CancelReason {
	case "":
	case "user", "cancel":
		return statusCancelled, "", ""
	default:
		return statusFailed, "", "回合被中断：" + res.CancelReason
	}
	if res.Err != "" {
		return statusFailed, "", res.Err
	}
	if res.StopReason == stopReasonCancelled {
		return statusFailed, "", "智能体中止了回合"
	}
	if !res.ReceivedTerminal {
		return statusFailed, "", "专家进程异常结束（没有收到终止事件）"
	}
	if res.AbnormalReason != "" {
		// The reason is a code. What the agent reported is in its notice block.
		failure = res.AbnormalReason
		for _, b := range envelope.Blocks {
			if b.Reason == res.AbnormalReason && b.Text != "" {
				failure += "：" + clip(b.Text, 1000)
			}
		}
		return statusFailed, "", failure
	}
	result = strings.TrimSpace(chatcontent.ExtractPlainText(raw))
	if result == "" || res.Empty {
		return statusFailed, "", "专家没有返回正文"
	}
	return "done", result, ""
}

func (e *engine) finish(id, status, result, failure, warning string) {
	e.finishTask(id, status, result, failure, warning, true)
}

func (e *engine) finishRunning(id, status, result, failure, warning string) {
	e.finishTask(id, status, result, failure, warning, false)
}

func (e *engine) finishTask(id, status, result, failure, warning string, allowQueued bool) {
	if _, err := store.WriteExec("UPDATE delegate_tasks SET status=?,result=?,error=?,warning=?,finished_at=CURRENT_TIMESTAMP WHERE id=? AND (status='running' OR (? AND status='queued'))",
		status, result, failure, warning, id, allowQueued); err != nil {
		slog.Error("delegate: finish task", "task", id, "err", err)
	}
}

func fingerprint(ctx context.Context, project string) ([32]byte, bool) {
	h := sha256.New()
	for _, args := range [][]string{{"status", "--porcelain"}, {"diff", "HEAD"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = project
		platform.HideWindow(cmd)
		data, err := cmd.Output()
		if err != nil {
			return [32]byte{}, false
		}
		h.Write(data)
		h.Write([]byte{0})
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, true
}
