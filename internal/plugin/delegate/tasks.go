package delegate

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"clawbench/internal/store"

	"github.com/google/uuid"
)

type taskInput struct {
	Member     string `json:"member"`
	Kind       string `json:"kind"`
	Task       string `json:"task"`
	Acceptance string `json:"acceptance"`
}

type taskState struct {
	Member     string `json:"member"`
	Kind       string `json:"kind"`
	Task       string `json:"task"`
	Acceptance string `json:"-"`
	ID         string `json:"id"`
	BatchID    string `json:"batchId"`
	LeadID     string `json:"-"`
	MemberID   string `json:"memberId"`
	Status     string `json:"status"`
	Result     string `json:"result"`
	Error      string `json:"error"`
	Warning    string `json:"warning"`
	CreatedAt  string `json:"createdAt"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

const taskColumns = "id,batch_id,lead_session_id,member_id,member_name,kind,task,acceptance,status,result,error,warning,created_at,started_at,finished_at"

func queryTasks(where string, args ...any) ([]taskState, error) {
	rows, err := store.ReadDB().Query("SELECT "+taskColumns+" FROM delegate_tasks "+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []taskState{}
	for rows.Next() {
		var t taskState
		if err := rows.Scan(&t.ID, &t.BatchID, &t.LeadID, &t.MemberID, &t.Member, &t.Kind, &t.Task, &t.Acceptance, &t.Status, &t.Result, &t.Error, &t.Warning, &t.CreatedAt, &t.StartedAt, &t.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func validateTasks(g group, inputs []taskInput) ([]taskState, error) {
	if len(inputs) == 0 {
		return nil, validation("DelegateTasksRequired")
	}
	names := make([]string, 0, len(g.Members))
	for _, m := range g.Members {
		names = append(names, m.Name)
	}
	out := make([]taskState, 0, len(inputs))
	for _, in := range inputs {
		i := slices.IndexFunc(g.Members, func(m member) bool { return strings.EqualFold(m.Name, strings.TrimSpace(in.Member)) })
		if i < 0 {
			return nil, validation("DelegateUnknownMember", "Member", in.Member, "Names", strings.Join(names, "、"))
		}
		m := g.Members[i]
		if !m.accepts(in.Kind) {
			return nil, validation("DelegateKindMismatch", "Member", m.Name, "Zone", m.Zone, "Kind", in.Kind)
		}
		if strings.TrimSpace(in.Task) == "" {
			return nil, validation("DelegateTasksRequired")
		}
		in.Member = m.Name
		out = append(out, taskState{
			Member: in.Member, Kind: in.Kind, Task: in.Task, Acceptance: in.Acceptance,
			ID: uuid.NewString(), MemberID: m.ID, Status: "queued",
		})
	}
	return out, nil
}

// accepts reports whether the member may be given a task of this kind.
func (m member) accepts(kind string) bool {
	if m.Zone == zoneReadonly {
		return slices.Contains(m.Uses, kind)
	}
	return kind == kindExecute
}

func submit(leadID string, inputs []taskInput) (string, []taskState, error) {
	g, err := snapshot(leadID)
	if err != nil {
		return "", nil, err
	}
	tasks, err := validateTasks(g, inputs)
	if err != nil {
		return "", nil, err
	}
	batch := uuid.NewString()
	tx, err := store.WriteBegin()
	if err != nil {
		return "", nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(context.Background(), `INSERT INTO delegate_batches(id,lead_session_id,queue_id)
		SELECT ?,id,? FROM chat_sessions WHERE id=? AND archived=0`, batch, "delegate-"+batch, leadID)
	if err != nil {
		return "", nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil, sql.ErrNoRows
	}
	for i := range tasks {
		t := &tasks[i]
		t.BatchID, t.LeadID = batch, leadID
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO delegate_tasks(id,batch_id,lead_session_id,member_id,member_name,kind,task,acceptance) VALUES(?,?,?,?,?,?,?,?)`,
			t.ID, batch, leadID, t.MemberID, t.Member, t.Kind, t.Task, t.Acceptance); err != nil {
			return "", nil, err
		}
	}
	return batch, tasks, tx.Commit()
}

type memberState struct {
	member
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`
}

type sessionState struct {
	Delegate     bool          `json:"delegate"`
	GroupName    string        `json:"groupName"`
	LeadApproves bool          `json:"leadApproves"`
	Members      []memberState `json:"members"`
	Tasks        []taskState   `json:"tasks"`
}

func readState(lead string, g group) (sessionState, error) {
	s := sessionState{Delegate: true, GroupName: g.Name, LeadApproves: g.LeadApproves, Members: []memberState{}}
	tasks, err := queryTasks(`WHERE lead_session_id=? AND (status IN ('queued','running')
		OR rowid IN (SELECT rowid FROM delegate_tasks WHERE lead_session_id=? ORDER BY rowid DESC LIMIT 50)) ORDER BY rowid DESC`, lead, lead)
	if err != nil {
		return s, err
	}
	for i := range tasks {
		tasks[i].Result = clip(tasks[i].Result, 2000)
	}
	s.Tasks = tasks
	for _, m := range g.Members {
		ms := memberState{member: m, Status: "idle"}
		_ = store.ReadDB().QueryRow("SELECT session_id FROM delegate_members WHERE lead_session_id=? AND member_id=?", lead, m.ID).Scan(&ms.SessionID)
		_ = store.ReadDB().QueryRow(`SELECT status FROM delegate_tasks WHERE lead_session_id=? AND member_id=? AND status IN ('queued','running') ORDER BY status DESC LIMIT 1`, lead, m.ID).Scan(&ms.Status)
		if e := current.Load(); e != nil && e.waiting(ms.SessionID) {
			ms.Status = "waiting_approval"
		}
		s.Members = append(s.Members, ms)
	}
	return s, nil
}

func taskMessage(m member, t taskState) string {
	p := fmt.Sprintf("你是委派成员「%s」。", m.Name)
	for _, part := range [][2]string{{"职责", m.Brief}, {"任务类型", t.Kind}, {"任务", t.Task}, {"验收要求", t.Acceptance}} {
		if part[1] != "" {
			p += "\n\n" + part[0] + "：" + part[1]
		}
	}
	p += "\n\n你不能再派活。最后用一段话总结结果。"
	if m.Zone == zoneReadonly {
		p += "\n\n你是只读成员，不得修改项目文件，直接用文字给结论。"
	}
	return p
}
