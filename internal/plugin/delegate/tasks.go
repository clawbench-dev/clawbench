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
	Member       string `json:"member"`
	Kind         string `json:"kind"`
	Task         string `json:"task"`
	Acceptance   string `json:"-"`
	ID           string `json:"id"`
	BatchID      string `json:"batchId"`
	LeadID       string `json:"-"`
	MemberID     string `json:"memberId"`
	Status       string `json:"status"`
	Result       string `json:"result"`
	Error        string `json:"error"`
	Warning      string `json:"warning"`
	CreatedAt    string `json:"createdAt"`
	StartedAt    string `json:"startedAt"`
	FinishedAt   string `json:"finishedAt"`
	Report       bool   `json:"report,omitempty"`
	SummaryLimit int    `json:"-"`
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
		if !m.Archived {
			names = append(names, m.Name)
		}
	}
	out := make([]taskState, 0, len(inputs))
	for _, in := range inputs {
		i := slices.IndexFunc(g.Members, func(m member) bool { return !m.Archived && strings.EqualFold(m.Name, strings.TrimSpace(in.Member)) })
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
	tx, err := store.WriteBegin()
	if err != nil {
		return "", nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	g, err := snapshotFrom(tx, leadID)
	if err != nil {
		return "", nil, err
	}
	tasks, err := validateTasks(g, inputs)
	if err != nil {
		return "", nil, err
	}
	batch := uuid.NewString()
	res, err := tx.ExecContext(context.Background(), `INSERT INTO delegate_batches(id,lead_session_id,queue_id)
		SELECT ?,id,? FROM chat_sessions WHERE id=? AND archived=0 AND NOT EXISTS
		(SELECT 1 FROM delegate_pauses WHERE lead_session_id=chat_sessions.id)`, batch, "delegate-"+batch, leadID)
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
	Title     string `json:"title,omitempty"`
	Direct    bool   `json:"direct,omitempty"`
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`
}

type sessionState struct {
	SummaryLimit int           `json:"summaryLimit"`
	Delegate     bool          `json:"delegate"`
	Paused       bool          `json:"paused"`
	GroupName    string        `json:"groupName"`
	LeadApproves bool          `json:"leadApproves"`
	Members      []memberState `json:"members"`
	Tasks        []taskState   `json:"tasks"`
}

func readState(lead string, g group) (sessionState, error) {
	s := sessionState{Delegate: true, GroupName: g.Name, LeadApproves: g.LeadApproves, Members: []memberState{}}
	s.Paused = Paused(lead)
	s.SummaryLimit = summaryLimit(g.SummaryLimit)
	tasks, err := queryTasks(`WHERE lead_session_id=? AND (status IN ('queued','running','paused')
		OR rowid IN (SELECT rowid FROM delegate_tasks WHERE lead_session_id=? ORDER BY rowid DESC LIMIT 50)) ORDER BY rowid DESC`, lead, lead)
	if err != nil {
		return s, err
	}
	for i := range tasks {
		summarize(&tasks[i], s.SummaryLimit)
	}
	s.Tasks = tasks
	for _, m := range g.Members {
		ms := memberState{member: m, Status: "idle"}
		auto := m.automatic(g.LeadApproves)
		ms.AutoApprove = &auto
		var queued bool
		_ = store.ReadDB().QueryRow(`SELECT dm.session_id, s.title, s.model, EXISTS(SELECT 1 FROM queued_messages WHERE session_id=dm.session_id)
			FROM delegate_members dm JOIN chat_sessions s ON s.id=dm.session_id WHERE lead_session_id=? AND member_id=?`,
			lead, m.ID).Scan(&ms.SessionID, &ms.Title, &ms.Model, &queued)
		if m.Archived {
			ms.Status = "archived"
			s.Members = append(s.Members, ms)
			continue
		}
		_ = store.ReadDB().QueryRow(`SELECT status FROM delegate_tasks WHERE lead_session_id=? AND member_id=? AND status IN ('queued','running','paused') ORDER BY status DESC LIMIT 1`, lead, m.ID).Scan(&ms.Status)
		if ms.SessionID != "" && ms.Status != "running" && ms.Status != "paused" {
			if runtime.Running(ms.SessionID) {
				ms.Status, ms.Direct = "running", true
			} else if queued {
				ms.Status, ms.Direct = "queued", true
			}
		}
		if e := current.Load(); e != nil && e.waiting(ms.SessionID) {
			ms.Status = "waiting_approval"
		}
		s.Members = append(s.Members, ms)
	}
	return s, nil
}

func taskMessage(m member, t taskState) string {
	p := fmt.Sprintf("你是委派成员「%s」。", m.Name)
	if m.WorkspacePath != "" {
		p += "\n只在已分配的 Git 工作树内操作，提交并回报分支和提交号，由主智能体合并：" + m.WorkspacePath
	}
	for _, part := range [][2]string{{"职责", m.Brief}, {"任务类型", t.Kind}, {"任务", t.Task}, {"验收要求", t.Acceptance}} {
		if part[1] != "" {
			p += "\n\n" + part[0] + "：" + part[1]
		}
	}
	p += fmt.Sprintf("\n\n你不能再派活。最终答复第一段以「摘要：」开头，%d 字以内写明结论、验证结果、风险和待决定事项。需要长报告时另起一行写「## 详情」，下方用 Markdown 给出证据、文件位置及复现步骤。平台自动保存 .md 报告，无需自行写文件。", summaryLimit(t.SummaryLimit))
	if t.StartedAt != "" {
		p += "\n\n本任务曾暂停。请先核实之前的进度，从中断处继续，不要重复已完成的操作。"
	}
	if m.Zone == zoneReadonly {
		p += "\n\n你是只读成员，不得修改项目文件，直接用文字给结论。"
	}
	return p
}
